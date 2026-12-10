//go:build desktop
// +build desktop

package main

import (
	"context"
	"errors"
	"time"

	"github.com/wangning19940904/AgentMux/internal/desktophost"
	"github.com/wangning19940904/AgentMux/remote"
)

// Setting a machine up from this computer, for hosted mode: the hub's SSH
// import runs on the central server, which cannot reach machines only this
// computer can. See internal/desktophost/sshsetup.go and remote/bootstrap.go.

// sshSetupTimeout covers installing AgentMux, which may install PostgreSQL.
const sshSetupTimeout = 15 * time.Minute

// ListLocalSSHHosts lists the hosts in this computer's ~/.ssh/config.
func (a *App) ListLocalSSHHosts() ([]remote.DiscoveredHost, error) {
	if a.currentHostingMode() != desktophost.ModeHosted {
		return nil, errNotHosted
	}
	return remote.DiscoverSSHHosts("")
}

// SetUpSSHHostFromThisComputer reaches a host in this computer's SSH config
// with this computer's keys, installs or checks AgentMux there, and has it
// join the hub with the pairing code the Console created. The machine then
// connects to the hub by itself; this computer keeps nothing about it.
func (a *App) SetUpSSHHostFromThisComputer(request desktophost.SSHSetupRequest) (desktophost.SSHSetupResult, error) {
	if a.currentHostingMode() != desktophost.ModeHosted {
		return desktophost.SSHSetupResult{}, errNotHosted
	}
	parent := a.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, sshSetupTimeout)
	defer cancel()
	setup := desktophost.SSHSetup{
		Discover: func() ([]remote.DiscoveredHost, error) { return remote.DiscoverSSHHosts("") },
		Bootstrap: func(ctx context.Context, request remote.BootstrapRequest) (remote.BootstrapResult, error) {
			return remote.Bootstrap(ctx, request, a.log)
		},
	}
	result, err := setup.Run(ctx, request)
	if a.log != nil {
		if err != nil {
			a.log.Warn("set up SSH host from this computer", "alias", request.SSHAlias, "err", err)
		} else if !result.ConfirmHostKey {
			a.log.Info("set up SSH host from this computer", "alias", request.SSHAlias, "installed", result.Installed, "already_joined", result.AlreadyJoined)
		}
	}
	return result, err
}

var errNotHosted = errors.New("setting up from this computer is for when AgentMux runs on a server")
