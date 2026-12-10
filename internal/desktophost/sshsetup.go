package desktophost

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/wangning19940904/AgentMux/remote"
)

// Setting a machine up from this computer, in hosted mode.
//
// The hub's own SSH discovery and import run on the central server with its
// keys. A machine only this computer reaches (intranet, VPN, a bastion only
// this computer has keys for) is set up from here instead: this computer's
// ~/.ssh/config, agent and keys reach it once, and it ends paired with the
// hub, which it then dials itself (remote.Bootstrap). Nothing is kept here.

// SSHSetupRequest is what the Console asks for. The machine is named by its
// alias in this computer's SSH config, never by an address the page gives,
// so the page cannot point this computer's keys anywhere else.
type SSHSetupRequest struct {
	SSHAlias string `json:"ssh_alias"`
	// HostKeyFingerprint is the key the person confirmed; empty asks.
	HostKeyFingerprint string `json:"host_key_fingerprint"`
	// JoinToken is the pairing code the Console created on the hub.
	JoinToken string `json:"join_token"`
	Name      string `json:"name"`
	// Replace moves a machine that belongs to another hub to this one.
	Replace bool `json:"replace,omitempty"`
}

// SSHSetupResult is how it went.
type SSHSetupResult struct {
	remote.BootstrapResult
	// ConfirmHostKey says nothing was done yet: the person confirms
	// HostKeyFingerprint and asks again with it.
	ConfirmHostKey bool `json:"confirm_host_key,omitempty"`
	// OtherHubURL says nothing was changed: the machine belongs to the hub
	// at this address. Asking again with Replace moves it here.
	OtherHubURL string `json:"other_hub_url,omitempty"`
	// Unreachable says nothing was done: this computer could not reach the
	// machine's SSH address (host:port) directly. A ProxyJump in its SSH
	// config entry, the hub's SSH config or pairing it are the ways on.
	Unreachable string `json:"unreachable,omitempty"`
}

// SSHSetup runs a setup with this computer's SSH config.
type SSHSetup struct {
	Discover  func() ([]remote.DiscoveredHost, error)
	Bootstrap func(context.Context, remote.BootstrapRequest) (remote.BootstrapResult, error)
}

// Run sets the machine up.
func (s SSHSetup) Run(ctx context.Context, request SSHSetupRequest) (SSHSetupResult, error) {
	alias := strings.TrimSpace(request.SSHAlias)
	if alias == "" {
		return SSHSetupResult{}, errors.New("choose a host from this computer's SSH config")
	}
	hosts, err := s.Discover()
	if err != nil {
		return SSHSetupResult{}, fmt.Errorf("read this computer's SSH config: %w", err)
	}
	var found *remote.DiscoveredHost
	for index := range hosts {
		if hosts[index].SSHAlias == alias {
			found = &hosts[index]
			break
		}
	}
	if found == nil {
		return SSHSetupResult{}, fmt.Errorf("%s is not a host in this computer's SSH config", alias)
	}
	name := strings.TrimSpace(request.Name)
	if name == "" {
		name = found.Name
	}
	result, err := s.Bootstrap(ctx, remote.BootstrapRequest{
		Host: remote.Host{
			Name: found.Name, Host: found.Host, Port: found.Port, User: found.User,
			KeyPath: found.KeyPath, SSHAlias: found.SSHAlias,
		},
		HostKeyFingerprint: strings.TrimSpace(request.HostKeyFingerprint),
		JoinToken:          request.JoinToken,
		Name:               name,
		Replace:            request.Replace,
	})
	var unknown *remote.UnknownHostKeyError
	if errors.As(err, &unknown) {
		return SSHSetupResult{
			BootstrapResult: remote.BootstrapResult{Name: found.Name, HostKeyFingerprint: unknown.Fingerprint},
			ConfirmHostKey:  true,
		}, nil
	}
	var other *remote.OtherHubError
	if errors.As(err, &other) {
		return SSHSetupResult{
			BootstrapResult: remote.BootstrapResult{Name: found.Name, HostKeyFingerprint: result.HostKeyFingerprint},
			OtherHubURL:     other.HubURL,
		}, nil
	}
	var unreachable *remote.UnreachableError
	if errors.As(err, &unreachable) {
		return SSHSetupResult{
			BootstrapResult: remote.BootstrapResult{Name: found.Name},
			Unreachable:     unreachable.Address,
		}, nil
	}
	if err != nil {
		return SSHSetupResult{}, err
	}
	return SSHSetupResult{BootstrapResult: result}, nil
}
