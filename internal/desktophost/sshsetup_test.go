package desktophost

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/remote"
)

func setupWith(hosts []remote.DiscoveredHost, run func(remote.BootstrapRequest) (remote.BootstrapResult, error)) (SSHSetup, *[]remote.BootstrapRequest) {
	var calls []remote.BootstrapRequest
	return SSHSetup{
		Discover: func() ([]remote.DiscoveredHost, error) { return hosts, nil },
		Bootstrap: func(_ context.Context, request remote.BootstrapRequest) (remote.BootstrapResult, error) {
			calls = append(calls, request)
			return run(request)
		},
	}, &calls
}

var intranetHost = remote.DiscoveredHost{
	Name: "build-box", SSHAlias: "build-box", Host: "10.8.0.12", Port: 2222, User: "ops",
	KeyPath: "/Users/me/.ssh/work", ProxyJump: "bastion",
}

func TestSSHSetupResolvesTheAliasFromThisComputersConfig(t *testing.T) {
	setup, calls := setupWith([]remote.DiscoveredHost{intranetHost}, func(request remote.BootstrapRequest) (remote.BootstrapResult, error) {
		return remote.BootstrapResult{Name: request.Name, DeviceID: "dev-7", HubURL: "https://hub.example"}, nil
	})
	result, err := setup.Run(context.Background(), SSHSetupRequest{
		SSHAlias: "build-box", HostKeyFingerprint: "SHA256:abc", JoinToken: "amxj_token",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.ConfirmHostKey || result.DeviceID != "dev-7" {
		t.Fatalf("result = %+v", result)
	}
	if len(*calls) != 1 {
		t.Fatalf("calls = %d", len(*calls))
	}
	got := (*calls)[0]
	if got.Host.Host != "10.8.0.12" || got.Host.Port != 2222 || got.Host.User != "ops" ||
		got.Host.KeyPath != "/Users/me/.ssh/work" || got.Host.SSHAlias != "build-box" ||
		got.HostKeyFingerprint != "SHA256:abc" || got.JoinToken != "amxj_token" || got.Name != "build-box" {
		t.Fatalf("bootstrap request = %+v", got)
	}
}

func TestSSHSetupRefusesAHostOutsideThisComputersConfig(t *testing.T) {
	setup, calls := setupWith([]remote.DiscoveredHost{intranetHost}, func(remote.BootstrapRequest) (remote.BootstrapResult, error) {
		return remote.BootstrapResult{}, nil
	})
	_, err := setup.Run(context.Background(), SSHSetupRequest{SSHAlias: "attacker.example", JoinToken: "amxj_token"})
	if err == nil || !strings.Contains(err.Error(), "not a host in this computer's SSH config") || len(*calls) != 0 {
		t.Fatalf("error = %v, calls = %d", err, len(*calls))
	}
}

func TestSSHSetupAsksToConfirmAnUnknownHostKey(t *testing.T) {
	setup, _ := setupWith([]remote.DiscoveredHost{intranetHost}, func(remote.BootstrapRequest) (remote.BootstrapResult, error) {
		return remote.BootstrapResult{}, &remote.UnknownHostKeyError{Fingerprint: "SHA256:new"}
	})
	result, err := setup.Run(context.Background(), SSHSetupRequest{SSHAlias: "build-box", JoinToken: "amxj_token"})
	if err != nil || !result.ConfirmHostKey || result.HostKeyFingerprint != "SHA256:new" {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
}

func TestSSHSetupPassesOnAnUnreachableHub(t *testing.T) {
	unreachable := &remote.HubUnreachableError{Machine: "build-box", Address: "hub.example:443", Err: errors.New("i/o timeout")}
	setup, _ := setupWith([]remote.DiscoveredHost{intranetHost}, func(remote.BootstrapRequest) (remote.BootstrapResult, error) {
		return remote.BootstrapResult{}, unreachable
	})
	_, err := setup.Run(context.Background(), SSHSetupRequest{SSHAlias: "build-box", JoinToken: "amxj_token"})
	if !errors.Is(err, unreachable) || !strings.Contains(err.Error(), "cannot reach the hub at hub.example:443") {
		t.Fatalf("error = %v", err)
	}
}

func TestSSHSetupReportsAnotherHubAndMovesTheMachineWhenAsked(t *testing.T) {
	setup, calls := setupWith([]remote.DiscoveredHost{intranetHost}, func(request remote.BootstrapRequest) (remote.BootstrapResult, error) {
		if !request.Replace {
			return remote.BootstrapResult{Name: "build-box", HostKeyFingerprint: "SHA256:key"},
				&remote.OtherHubError{Machine: "build-box", HubURL: "https://old-hub.example"}
		}
		return remote.BootstrapResult{Name: "build-box", HubURL: "https://hub.example", DeviceID: "dev-9"}, nil
	})
	result, err := setup.Run(context.Background(), SSHSetupRequest{SSHAlias: "build-box", JoinToken: "amxj_token", HostKeyFingerprint: "SHA256:key"})
	if err != nil || result.OtherHubURL != "https://old-hub.example" || result.HostKeyFingerprint != "SHA256:key" || result.DeviceID != "" {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
	moved, err := setup.Run(context.Background(), SSHSetupRequest{SSHAlias: "build-box", JoinToken: "amxj_token", HostKeyFingerprint: "SHA256:key", Replace: true})
	if err != nil || moved.OtherHubURL != "" || moved.DeviceID != "dev-9" || len(*calls) != 2 || !(*calls)[1].Replace {
		t.Fatalf("moved = %+v, err = %v, calls = %+v", moved, err, *calls)
	}
}

func TestSSHSetupReportsAMachineThisComputerCannotReach(t *testing.T) {
	setup, _ := setupWith([]remote.DiscoveredHost{intranetHost}, func(remote.BootstrapRequest) (remote.BootstrapResult, error) {
		return remote.BootstrapResult{}, &remote.UnreachableError{Address: "[2001:db8::7]:22", Err: errors.New("i/o timeout")}
	})
	result, err := setup.Run(context.Background(), SSHSetupRequest{SSHAlias: "build-box", JoinToken: "amxj_token"})
	if err != nil || result.Unreachable != "[2001:db8::7]:22" || result.Name != "build-box" || result.DeviceID != "" {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
}
