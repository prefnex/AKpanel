package middleware

import (
	"github.com/goravel/framework/contracts/http"

	"goravel/app/services"
)

// InternalGateMiddleware refuses requests that reached the internal port without going
// through the front listener or our nginx (see services/proxy_trust.go): a hosting
// account's code on this machine must not be able to call the panel directly.
type InternalGateMiddleware struct{}

func NewInternalGateMiddleware() *InternalGateMiddleware { return &InternalGateMiddleware{} }

func (m *InternalGateMiddleware) Signature() string { return "internal_gate" }

func (m *InternalGateMiddleware) Handle(ctx http.Context) {
	r := ctx.Request()
	if services.TrustedFront(r.Header(services.FrontHeader, "")) || services.TrustedProxy(r.Header(services.ProxyHeader, "")) {
		r.Next()
		return
	}
	r.AbortWithStatusJson(403, http.Json{"status": false, "message": "Forbidden: use the panel's public ports."})
}
