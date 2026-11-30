package slack

import (
	"fmt"
	"time"

	slackapi "github.com/slack-go/slack"
	"github.com/wangning19940904/AgentMux/core"
)

func (platform *Platform) beginHealth() {
	now := platform.now()
	platform.healthMu.Lock()
	platform.closing = false
	platform.healthState = core.ChannelStateStarting
	platform.healthError = ""
	platform.healthStartedAt = now
	platform.connectedAt = time.Time{}
	platform.lastHeartbeatAt = time.Time{}
	platform.lastEventAt = time.Time{}
	platform.lastInboundAt = time.Time{}
	platform.healthMu.Unlock()
}

func (platform *Platform) markClosing() {
	platform.healthMu.Lock()
	platform.closing = true
	platform.healthMu.Unlock()
}

func (platform *Platform) markConnecting() {
	platform.healthMu.Lock()
	if !platform.closing {
		if platform.connectedAt.IsZero() {
			platform.healthState = core.ChannelStateStarting
		} else {
			platform.healthState = core.ChannelStateReconnecting
			platform.healthError = "Slack Socket Mode is reconnecting"
		}
	}
	platform.healthMu.Unlock()
}

func (platform *Platform) markReady() {
	now := platform.now()
	platform.healthMu.Lock()
	if !platform.closing {
		platform.healthState = core.ChannelStateRunning
		platform.healthError = ""
		platform.connectedAt = now
		platform.lastHeartbeatAt = now
	}
	platform.healthMu.Unlock()
}

func (platform *Platform) markDisconnected() {
	platform.healthMu.Lock()
	if !platform.closing {
		platform.healthState = core.ChannelStateReconnecting
		platform.healthError = "Slack Socket Mode disconnected; waiting for reconnect"
	}
	platform.healthMu.Unlock()
}

func (platform *Platform) markError(err error) {
	platform.healthMu.Lock()
	if !platform.closing {
		platform.healthState = core.ChannelStateError
		if err != nil {
			platform.healthError = err.Error()
		} else {
			platform.healthError = "Slack Socket Mode connection failed"
		}
	}
	platform.healthMu.Unlock()
}

func (platform *Platform) markConnectionError(data any) {
	message := "Slack Socket Mode connection error"
	if event, ok := data.(*slackapi.ConnectionErrorEvent); ok && event != nil && event.ErrorObj != nil {
		message = fmt.Sprintf("Slack Socket Mode connection error: %v", event.ErrorObj)
	}
	platform.healthMu.Lock()
	if !platform.closing {
		platform.healthState = core.ChannelStateReconnecting
		platform.healthError = message
	}
	platform.healthMu.Unlock()
}

func (platform *Platform) markIncomingError(data any) {
	message := "Slack Socket Mode incoming event error"
	if event, ok := data.(*slackapi.IncomingEventError); ok && event != nil && event.ErrorObj != nil {
		message = fmt.Sprintf("Slack Socket Mode incoming error: %v", event.ErrorObj)
	}
	platform.healthMu.Lock()
	if !platform.closing && platform.healthState == core.ChannelStateRunning {
		platform.healthError = message
	}
	platform.healthMu.Unlock()
}

func (platform *Platform) markEvent() {
	now := platform.now()
	platform.healthMu.Lock()
	if !platform.closing {
		platform.lastEventAt = now
		platform.lastHeartbeatAt = now
		if platform.healthState == core.ChannelStateDegraded {
			platform.healthState = core.ChannelStateRunning
			platform.healthError = ""
		}
	}
	platform.healthMu.Unlock()
}

func (platform *Platform) markInbound() {
	now := platform.now()
	platform.healthMu.Lock()
	if !platform.closing {
		platform.lastInboundAt = now
	}
	platform.healthMu.Unlock()
}

func (platform *Platform) ChannelHealth() core.PlatformHealth {
	now := platform.now()
	platform.healthMu.Lock()
	health := core.PlatformHealth{
		State:           platform.healthState,
		Connected:       platform.healthState == core.ChannelStateRunning,
		Error:           platform.healthError,
		CheckedAt:       now,
		ConnectedAt:     platform.connectedAt,
		LastHeartbeatAt: platform.lastHeartbeatAt,
		LastEventAt:     platform.lastEventAt,
		LastInboundAt:   platform.lastInboundAt,
	}
	startedAt := platform.healthStartedAt
	platform.healthMu.Unlock()

	if health.State == "" {
		health.State = core.ChannelStateStarting
	}
	if health.State == core.ChannelStateStarting && !startedAt.IsZero() && now.Sub(startedAt) > defaultSlackStartupTimeout {
		health.State = core.ChannelStateDegraded
		health.Connected = false
		health.Error = "Slack Socket Mode did not become ready within 45 seconds"
	}
	return health
}
