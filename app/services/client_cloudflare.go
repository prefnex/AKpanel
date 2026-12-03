package services

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Cloudflare for hosting accounts: the account connects its own API token, then manages
// the DNS records of its domains on Cloudflare (proxied or not), purges the cache and sets
// SSL mode, Always Use HTTPS and development mode. Only zones whose name is a domain of the
// account are reachable.

const cloudflareAPI = "https://api.cloudflare.com/client/v4"

func cloudflareSecretPath(username string) string {
	return filepath.Join("/etc/akpanel/secrets/cloudflare", username+".json")
}

type cloudflareCreds struct {
	Token       string `json:"token"`
	ConnectedAt string `json:"connected_at"`
}

func readCloudflareCreds(username string) (cloudflareCreds, bool) {
	var c cloudflareCreds
	b, err := os.ReadFile(cloudflareSecretPath(username))
	if err != nil || json.Unmarshal(b, &c) != nil || c.Token == "" {
		return c, false
	}
	return c, true
}

type cfResponse struct {
	Success bool            `json:"success"`
	Errors  []cfError       `json:"errors"`
	Result  json.RawMessage `json:"result"`
}

type cfError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

var cfClient = &http.Client{Timeout: 25 * time.Second}

// cfCall performs one Cloudflare API request and decodes result into out.
func cfCall(token, method, path string, body any, out any) error {
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, cloudflareAPI+path, rdr)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := cfClient.Do(req)
	if err != nil {
		return fmt.Errorf("Cloudflare is not reachable: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	var r cfResponse
	if err := json.Unmarshal(raw, &r); err != nil {
		return fmt.Errorf("Cloudflare answered %s", resp.Status)
	}
	if !r.Success {
		msgs := []string{}
		for _, e := range r.Errors {
			msgs = append(msgs, e.Message)
		}
		if len(msgs) == 0 {
			msgs = append(msgs, resp.Status)
		}
		return fmt.Errorf("Cloudflare: %s", strings.Join(msgs, "; "))
	}
	if out != nil {
		return json.Unmarshal(r.Result, out)
	}
	return nil
}

// CloudflareStatus is the account's connection.
type CloudflareStatus struct {
	Connected   bool             `json:"connected"`
	ConnectedAt string           `json:"connected_at,omitempty"`
	Zones       []CloudflareZone `json:"zones"`
}

// CloudflareZone is a Cloudflare zone that matches one of the account's domains.
type CloudflareZone struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Status      string   `json:"status"` // active | pending …
	NameServers []string `json:"name_servers"`
	Paused      bool     `json:"paused"`
	Plan        string   `json:"plan"`
}

// ConnectCloudflare verifies a token and stores it for the account.
func (c *ClientService) ConnectCloudflare(username, token string) error {
	token = strings.TrimSpace(token)
	if len(token) < 30 || strings.ContainsAny(token, " \n\r\t") {
		return fmt.Errorf("paste a Cloudflare API token (My Profile → API Tokens)")
	}
	var v struct {
		Status string `json:"status"`
	}
	if err := cfCall(token, "GET", "/user/tokens/verify", nil, &v); err != nil {
		return fmt.Errorf("Cloudflare did not accept this token (%v): copy the whole token from the page shown after Create token", err)
	}
	if v.Status != "active" {
		return fmt.Errorf("the token is %s", v.Status)
	}
	b, _ := json.Marshal(cloudflareCreds{Token: token, ConnectedAt: time.Now().Format("2006-01-02 15:04")})
	if err := os.MkdirAll(filepath.Dir(cloudflareSecretPath(username)), 0700); err != nil {
		return err
	}
	return os.WriteFile(cloudflareSecretPath(username), b, 0600)
}

// DisconnectCloudflare forgets the account's token.
func (c *ClientService) DisconnectCloudflare(username string) error {
	err := os.Remove(cloudflareSecretPath(username))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// CloudflareStatus lists the zones of the token that are domains of the account.
func (c *ClientService) CloudflareStatus(username string) (*CloudflareStatus, error) {
	creds, ok := readCloudflareCreds(username)
	st := &CloudflareStatus{Zones: []CloudflareZone{}}
	if !ok {
		return st, nil
	}
	st.Connected, st.ConnectedAt = true, creds.ConnectedAt
	domains := cfDomains(username)
	for page := 1; page <= 20; page++ {
		var zones []struct {
			ID          string   `json:"id"`
			Name        string   `json:"name"`
			Status      string   `json:"status"`
			NameServers []string `json:"name_servers"`
			Paused      bool     `json:"paused"`
			Plan        struct {
				Name string `json:"name"`
			} `json:"plan"`
		}
		if err := cfCall(creds.Token, "GET", fmt.Sprintf("/zones?per_page=50&page=%d", page), nil, &zones); err != nil {
			return st, err
		}
		for _, z := range zones {
			if domains[strings.ToLower(z.Name)] {
				st.Zones = append(st.Zones, CloudflareZone{ID: z.ID, Name: z.Name, Status: z.Status, NameServers: z.NameServers, Paused: z.Paused, Plan: z.Plan.Name})
			}
		}
		if len(zones) < 50 {
			break
		}
	}
	return st, nil
}

// cfZone resolves a zone of the account by domain name.
func (c *ClientService) cfZone(username, d string) (string, string, error) {
	creds, ok := readCloudflareCreds(username)
	if !ok {
		return "", "", fmt.Errorf("connect Cloudflare first")
	}
	d = strings.ToLower(strings.TrimSpace(d))
	if !cfDomains(username)[d] {
		return "", "", fmt.Errorf("%s is not a domain of this account", d)
	}
	var zones []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := cfCall(creds.Token, "GET", "/zones?name="+url.QueryEscape(d), nil, &zones); err != nil {
		return "", "", err
	}
	if len(zones) == 0 || !strings.EqualFold(zones[0].Name, d) {
		return "", "", fmt.Errorf("%s is not on this Cloudflare account (or the token cannot see it)", d)
	}
	return creds.Token, zones[0].ID, nil
}

// CFRecord is a Cloudflare DNS record.
type CFRecord struct {
	ID       string `json:"id,omitempty"`
	Type     string `json:"type"`
	Name     string `json:"name"`
	Content  string `json:"content"`
	TTL      int    `json:"ttl"`
	Proxied  bool   `json:"proxied"`
	Priority *int   `json:"priority,omitempty"`
	Comment  string `json:"comment,omitempty"`
}

// CloudflareRecords lists the DNS records of a zone.
func (c *ClientService) CloudflareRecords(username, d string) ([]CFRecord, error) {
	token, zone, err := c.cfZone(username, d)
	if err != nil {
		return nil, err
	}
	out := []CFRecord{}
	for page := 1; page <= 20; page++ {
		var recs []CFRecord
		if err := cfCall(token, "GET", fmt.Sprintf("/zones/%s/dns_records?per_page=100&page=%d", zone, page), nil, &recs); err != nil {
			return nil, err
		}
		out = append(out, recs...)
		if len(recs) < 100 {
			break
		}
	}
	return out, nil
}

var cfRecordTypes = map[string]bool{"A": true, "AAAA": true, "CNAME": true, "MX": true, "TXT": true, "SRV": true, "CAA": true, "NS": true}

// SaveCloudflareRecord creates (no ID) or updates a record.
func (c *ClientService) SaveCloudflareRecord(username, d string, r CFRecord) error {
	token, zone, err := c.cfZone(username, d)
	if err != nil {
		return err
	}
	r.Type = strings.ToUpper(strings.TrimSpace(r.Type))
	if !cfRecordTypes[r.Type] {
		return fmt.Errorf("record type %s is not supported here", r.Type)
	}
	if strings.TrimSpace(r.Name) == "" || strings.TrimSpace(r.Content) == "" {
		return fmt.Errorf("name and content are required")
	}
	if r.TTL <= 0 {
		r.TTL = 1 // automatic
	}
	if r.Type != "A" && r.Type != "AAAA" && r.Type != "CNAME" {
		r.Proxied = false
	}
	id := r.ID
	r.ID = ""
	if id == "" {
		return cfCall(token, "POST", "/zones/"+zone+"/dns_records", r, nil)
	}
	return cfCall(token, "PUT", "/zones/"+zone+"/dns_records/"+url.PathEscape(id), r, nil)
}

// DeleteCloudflareRecord removes a record.
func (c *ClientService) DeleteCloudflareRecord(username, d, id string) error {
	token, zone, err := c.cfZone(username, d)
	if err != nil {
		return err
	}
	return cfCall(token, "DELETE", "/zones/"+zone+"/dns_records/"+url.PathEscape(id), nil, nil)
}

// CloudflareSettings are the zone switches the panel shows.
type CloudflareSettings struct {
	SSL              string `json:"ssl"` // off | flexible | full | strict
	AlwaysUseHTTPS   bool   `json:"always_use_https"`
	DevelopmentMode  bool   `json:"development_mode"`
	MinTLSVersion    string `json:"min_tls_version"`
	AutomaticHTTPSRw bool   `json:"automatic_https_rewrites"`
}

func (c *ClientService) CloudflareZoneSettings(username, d string) (*CloudflareSettings, error) {
	token, zone, err := c.cfZone(username, d)
	if err != nil {
		return nil, err
	}
	var list []struct {
		ID    string          `json:"id"`
		Value json.RawMessage `json:"value"`
	}
	if err := cfCall(token, "GET", "/zones/"+zone+"/settings", nil, &list); err != nil {
		return nil, err
	}
	s := &CloudflareSettings{}
	str := func(v json.RawMessage) string { var x string; _ = json.Unmarshal(v, &x); return x }
	for _, it := range list {
		switch it.ID {
		case "ssl":
			s.SSL = str(it.Value)
		case "always_use_https":
			s.AlwaysUseHTTPS = str(it.Value) == "on"
		case "development_mode":
			s.DevelopmentMode = str(it.Value) == "on"
		case "min_tls_version":
			s.MinTLSVersion = str(it.Value)
		case "automatic_https_rewrites":
			s.AutomaticHTTPSRw = str(it.Value) == "on"
		}
	}
	return s, nil
}

// SetCloudflareSetting changes one zone setting.
func (c *ClientService) SetCloudflareSetting(username, d, setting, value string) error {
	allowed := map[string][]string{
		"ssl":                      {"off", "flexible", "full", "strict"},
		"always_use_https":         {"on", "off"},
		"development_mode":         {"on", "off"},
		"automatic_https_rewrites": {"on", "off"},
		"min_tls_version":          {"1.0", "1.1", "1.2", "1.3"},
	}
	ok := false
	for _, v := range allowed[setting] {
		if v == value {
			ok = true
		}
	}
	if !ok {
		return fmt.Errorf("invalid setting")
	}
	token, zone, err := c.cfZone(username, d)
	if err != nil {
		return err
	}
	return cfCall(token, "PATCH", "/zones/"+zone+"/settings/"+setting, map[string]string{"value": value}, nil)
}

// PurgeCloudflareCache purges everything, or the given URLs.
func (c *ClientService) PurgeCloudflareCache(username, d string, urls []string) error {
	token, zone, err := c.cfZone(username, d)
	if err != nil {
		return err
	}
	var body any = map[string]bool{"purge_everything": true}
	if len(urls) > 0 {
		if len(urls) > 30 {
			return fmt.Errorf("at most 30 URLs at a time")
		}
		body = map[string][]string{"files": urls}
	}
	return cfCall(token, "POST", "/zones/"+zone+"/purge_cache", body, nil)
}

// PushZoneToCloudflare copies the records of the local zone that Cloudflare does not have
// yet (same type and name). Records Cloudflare manages itself (NS, SOA) are skipped.
func (c *ClientService) PushZoneToCloudflare(username, d string) (int, int, error) {
	token, zone, err := c.cfZone(username, d)
	if err != nil {
		return 0, 0, err
	}
	local, err := c.dnsService.GetZone(d)
	if err != nil || local == nil {
		return 0, 0, fmt.Errorf("%s has no DNS zone on this server", d)
	}
	existing, err := c.CloudflareRecords(username, d)
	if err != nil {
		return 0, 0, err
	}
	have := map[string]bool{}
	for _, r := range existing {
		have[r.Type+" "+strings.ToLower(r.Name)+" "+r.Content] = true
	}
	added, skipped := 0, 0
	for _, r := range local.Records {
		if r.Type == "SOA" || r.Type == "NS" || !cfRecordTypes[r.Type] {
			continue
		}
		name := r.Name
		switch {
		case name == "@" || name == "":
			name = d
		case !strings.HasSuffix(strings.TrimSuffix(name, "."), d):
			name = name + "." + d
		}
		name = strings.TrimSuffix(name, ".")
		content := strings.TrimSuffix(r.Value, ".")
		if r.Type == "TXT" {
			content = strings.Trim(r.Value, `"`)
		}
		if have[r.Type+" "+strings.ToLower(name)+" "+content] {
			skipped++
			continue
		}
		rec := CFRecord{Type: r.Type, Name: name, Content: content, TTL: 1}
		if r.Type == "MX" || r.Type == "SRV" {
			p := r.Priority
			rec.Priority = &p
		}
		if err := cfCall(token, "POST", "/zones/"+zone+"/dns_records", rec, nil); err != nil {
			skipped++
			continue
		}
		added++
	}
	return added, skipped, nil
}
