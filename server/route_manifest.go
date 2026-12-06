package server

import "net/http"

type RouteStability string

const (
	RouteStable RouteStability = "stable"
	RouteBeta   RouteStability = "beta"
)

type PublicRouteSpec struct {
	Method    string
	Path      string
	Stability RouteStability
}

// publicRouteManifest is the single inventory for the versioned public API.
// OpenAPI and mux registration are checked against it.
var publicRouteManifest = []PublicRouteSpec{
	{http.MethodGet, "/api/v1/event-sources", RouteBeta},
	{http.MethodGet, "/api/v1/event-subscriptions", RouteBeta},
	{http.MethodPost, "/api/v1/event-subscriptions", RouteBeta},
	{http.MethodDelete, "/api/v1/event-subscriptions", RouteBeta},
	{http.MethodPost, "/api/v1/event-subscriptions/test", RouteBeta},
	{http.MethodPost, "/api/v1/event-subscriptions/rotate-secret", RouteBeta},
	{http.MethodGet, "/api/v1/event-deliveries", RouteBeta},
	{http.MethodPost, "/api/v1/event-deliveries/retry", RouteBeta},

	{http.MethodGet, "/api/v1/capabilities", RouteStable},
	{http.MethodGet, "/api/v1/status", RouteStable},
	{http.MethodPost, "/api/v1/invocations", RouteStable},
	{http.MethodPost, "/api/v1/invocations/stream", RouteStable},
	{http.MethodPost, "/api/v1/send", RouteStable},
	{http.MethodGet, "/api/v1/agent-instances", RouteStable},
	{http.MethodPost, "/api/v1/agent-instances", RouteStable},
	{http.MethodDelete, "/api/v1/agent-instances", RouteStable},
	{http.MethodGet, "/api/v1/channels", RouteStable},
	{http.MethodPost, "/api/v1/channels", RouteStable},
	{http.MethodDelete, "/api/v1/channels", RouteStable},
	{http.MethodPost, consoleSessionEndpoint, RouteStable},
	{http.MethodGet, consoleEnterPath, RouteStable},
	{http.MethodGet, "/api/v1/orchestrations", RouteBeta},
	{http.MethodPost, "/api/v1/orchestrations", RouteBeta},
	{http.MethodPost, "/api/v1/orchestrations/cancel", RouteBeta},
	{http.MethodGet, "/api/v1/triggers", RouteBeta},
	{http.MethodPost, "/api/v1/triggers", RouteBeta},
	{http.MethodDelete, "/api/v1/triggers", RouteBeta},
	{http.MethodPost, "/api/v1/triggers/run", RouteBeta},
	{http.MethodGet, "/api/v1/usage", RouteBeta},
	{http.MethodPost, "/api/v1/super-agents/dispatch/start", RouteBeta},
	{http.MethodPost, "/api/v1/super-agents/dispatch/read", RouteBeta},
	{http.MethodPost, "/api/v1/super-agents/ask/start", RouteBeta},
	{http.MethodPost, "/api/v1/super-agents/ask/read", RouteBeta},
	{http.MethodGet, "/api/v1/frameworks/health", RouteBeta},
	{http.MethodPost, "/api/v1/frameworks/health/recheck", RouteBeta},
	{http.MethodGet, "/api/v1/frameworks/health/settings", RouteBeta},
	{http.MethodPut, "/api/v1/frameworks/health/settings", RouteBeta},
	{http.MethodGet, "/api/v1/frameworks/scheduling", RouteBeta},
	{http.MethodPut, "/api/v1/frameworks/scheduling/settings", RouteBeta},
	{http.MethodGet, "/api/v1/super-agents/plans", RouteBeta},
	{http.MethodPost, "/api/v1/super-agents/plans/approve", RouteBeta},
	{http.MethodPost, "/api/v1/super-agents/plans/decline", RouteBeta},
	{http.MethodGet, "/api/v1/needs-you", RouteBeta},
	{http.MethodGet, "/api/v1/super-agents/memory/history", RouteBeta},
	{http.MethodPost, "/api/v1/super-agents/memory/restore", RouteBeta},
	{http.MethodGet, "/api/v1/super-agents/memory/topics", RouteBeta},
	{http.MethodPost, "/api/v1/super-agents/memory/topics/move", RouteBeta},
	{http.MethodGet, "/api/v1/super-agents/persona", RouteBeta},
	{http.MethodPut, "/api/v1/super-agents/persona", RouteBeta},
	{http.MethodGet, "/api/v1/super-agents/questions", RouteBeta},
	{http.MethodGet, "/api/v1/super-agents/tickets/diff", RouteBeta},
	{http.MethodGet, "/api/v1/checkpoints", RouteBeta},
	{http.MethodGet, "/api/v1/checkpoints/diff", RouteBeta},
	{http.MethodPost, "/api/v1/checkpoints/restore", RouteBeta},
	{http.MethodPost, "/api/v1/super-agents/tickets/notes", RouteBeta},
	{http.MethodPost, "/api/v1/super-agents/questions/answer", RouteBeta},
	{http.MethodGet, "/api/v1/super-agents/trust", RouteBeta},
	{http.MethodDelete, "/api/v1/super-agents/trust", RouteBeta},
	{http.MethodPost, "/api/v1/devices/passive", RouteBeta},
	{http.MethodPost, "/api/v1/link/passive", RouteBeta},
	{http.MethodDelete, "/api/v1/link/passive", RouteBeta},
	{http.MethodGet, "/api/v1/worktree-commands", RouteBeta},
	{http.MethodPost, "/api/v1/worktree-commands/approve", RouteBeta},
	{http.MethodDelete, "/api/v1/worktree-commands", RouteBeta},
	{http.MethodGet, "/api/v1/worktree-commands/runs", RouteBeta},
}
