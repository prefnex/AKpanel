package controllers

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"time"

	goravelhttp "github.com/goravel/framework/contracts/http"
)

// AdminerController proxies /adminer to the loopback Adminer vhost (127.0.0.1:8087). The
// vhost strips the /adminer prefix; REQUEST_URI keeps it, so Adminer's links stay right.
// The response is rebuilt through Goravel (status, headers, cookies), like the phpMyAdmin
// proxy: writing to the raw writer lets the framework turn redirects into 200s.
type AdminerController struct {
	client *http.Client
}

func NewAdminerController() *AdminerController {
	return &AdminerController{client: &http.Client{
		Timeout:       300 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (a *AdminerController) Proxy(ctx goravelhttp.Context) goravelhttp.Response {
	req := ctx.Request().Origin()
	if req.URL.Path == "/adminer" {
		return ctx.Response().Redirect(301, "/adminer/")
	}
	body, err := io.ReadAll(io.LimitReader(req.Body, 512<<20))
	if err != nil {
		return ctx.Response().Status(400).String("request too large")
	}
	target := "http://127.0.0.1:8087" + req.URL.Path
	if req.URL.RawQuery != "" {
		target += "?" + req.URL.RawQuery
	}
	out, err := http.NewRequest(req.Method, target, bytes.NewReader(body))
	if err != nil {
		return ctx.Response().Status(500).String(err.Error())
	}
	for k, vs := range req.Header {
		if strings.EqualFold(k, "Host") || hopByHopHeaders[k] {
			continue
		}
		for _, v := range vs {
			out.Header.Add(k, v)
		}
	}
	// Uncompressed from the backend: the panel compresses responses itself.
	out.Header.Del("Accept-Encoding")
	out.Host = "127.0.0.1:8087"
	out.Header.Set("X-Forwarded-Host", req.Host)
	out.Header.Set("X-Forwarded-Proto", requestForwardedProto(req))
	out.Header.Set("X-Forwarded-Prefix", "/adminer")
	resp, err := a.client.Do(out)
	if err != nil {
		return ctx.Response().Status(502).String("Adminer is not available. Ask the server administrator to install PostgreSQL or Adminer.")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return ctx.Response().Status(502).String("Adminer proxy read failed")
	}
	res := ctx.Response()
	for _, c := range resp.Cookies() {
		res.Cookie(goravelhttp.Cookie{
			Name: c.Name, Value: c.Value, Path: "/adminer/", Expires: c.Expires, MaxAge: c.MaxAge,
			Secure: requestForwardedProto(req) == "https", HttpOnly: c.HttpOnly, SameSite: "lax",
		})
	}
	for k, vs := range resp.Header {
		if strings.EqualFold(k, "Set-Cookie") || hopByHopHeaders[k] {
			continue
		}
		for _, v := range vs {
			if strings.EqualFold(k, "Location") {
				v = strings.Replace(v, "http://127.0.0.1:8087", "", 1)
			}
			res.Header(k, v)
		}
	}
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "text/html; charset=utf-8"
	}
	return res.Status(resp.StatusCode).Data(ct, data)
}
