package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// The network listener (docs/architecture/agent-network.md §5.1): a
// separate address, [network] listen, that serves NetworkMux and nothing
// else. The management API is never served there and the bridge token is
// never read there; every caller is authenticated by signature.

const (
	networkReadHeaderTimeout = 10 * time.Second
	networkReadTimeout       = 30 * time.Second
	networkWriteTimeout      = 30 * time.Second
	networkIdleTimeout       = 2 * time.Minute
	networkMaxHeaderBytes    = 16 << 10
)

// startNetwork starts the Agent Network with the server: the listener, at
// [network] listen or else at the address the Console set, and the retrying
// of envelopes for other hubs.
func (s *Server) startNetwork(ctx context.Context) error {
	if _, peering := s.networkServices(); peering != nil {
		go peering.Run(ctx)
	}
	s.net.switchMu.Lock()
	defer s.net.switchMu.Unlock()
	s.net.mu.Lock()
	s.net.runCtx = ctx
	s.net.mu.Unlock()
	if strings.TrimSpace(s.cfg.Network.Listen) != "" {
		stop, err := s.startNetworkListener(ctx)
		if err != nil {
			return err
		}
		s.setNetworkListener(stop, "")
		return nil
	}
	// The Console's address does not stop the server when it cannot be
	// opened, as a port taken since it was set would; the Hubs tab says why.
	addr := s.storedNetworkListen(ctx)
	if addr == "" {
		return nil
	}
	stop, err := s.openNetworkListener(ctx, addr)
	if err != nil {
		s.log.Warn("network listener not started", "addr", addr, "err", err)
		s.setNetworkListener(nil, err.Error())
		return nil
	}
	s.setNetworkListener(stop, "")
	return nil
}

// storedNetworkListen is the listener address the Console set, if any. It
// reads the store without creating the hub's identity.
func (s *Server) storedNetworkListen(ctx context.Context) string {
	if s.st == nil {
		return ""
	}
	record, err := s.st.GetNetworkIdentity(ctx)
	if err != nil {
		s.log.Warn("read network listener address", "err", err)
		return ""
	}
	if record == nil {
		return ""
	}
	return strings.TrimSpace(record.Listen)
}

func (s *Server) setNetworkListener(stop func(), listenError string) {
	s.net.mu.Lock()
	s.net.listenStop, s.net.listenError = stop, listenError
	s.net.mu.Unlock()
}

// errNetworkListenConfigured refuses a change of address from the Console
// while config.toml sets one.
var errNetworkListenConfigured = errors.New("the network listener is set by [network] listen in config.toml; change it there")

// switchNetworkListen turns the listener the Console controls on at addr, or
// off when addr is empty, and keeps the address for the next start. When the
// new address cannot be opened the old listener is put back and nothing is
// kept.
func (s *Server) switchNetworkListen(ctx context.Context, addr string) error {
	if strings.TrimSpace(s.cfg.Network.Listen) != "" {
		return errNetworkListenConfigured
	}
	if s.st == nil {
		return errNetworkNeedsStore
	}
	s.net.switchMu.Lock()
	defer s.net.switchMu.Unlock()
	s.net.mu.Lock()
	runCtx, oldStop, listening := s.net.runCtx, s.net.listenStop, s.net.listenAddress != ""
	s.net.mu.Unlock()
	if runCtx == nil {
		runCtx = context.WithoutCancel(ctx)
	}
	oldAddr := s.storedNetworkListen(ctx)
	if addr == oldAddr && (listening || addr == "") {
		s.setNetworkListener(oldStop, "")
		return nil
	}
	if oldStop != nil {
		oldStop()
	}
	s.setNetworkListener(nil, "")
	restore := func() {
		if oldAddr == "" || !listening {
			return
		}
		if stop, err := s.openNetworkListener(runCtx, oldAddr); err == nil {
			s.setNetworkListener(stop, "")
		}
	}
	var stop func()
	if addr != "" {
		var err error
		if stop, err = s.openNetworkListener(runCtx, addr); err != nil {
			restore()
			return err
		}
	}
	if err := s.st.SetNetworkListen(ctx, addr); err != nil {
		if stop != nil {
			stop()
		}
		restore()
		return err
	}
	s.setNetworkListener(stop, "")
	return nil
}

// startNetworkListener opens the network listener at [network] listen.
func (s *Server) startNetworkListener(ctx context.Context) (stop func(), err error) {
	addr := strings.TrimSpace(s.cfg.Network.Listen)
	if addr == "" {
		return func() {}, nil
	}
	return s.openNetworkListener(ctx, addr)
}

// openNetworkListener opens the network listener at addr. It stops when ctx
// ends, or when stop is called, which waits until it has. It fails loudly: a
// hub that was told to listen and cannot should not start as if it were fine.
func (s *Server) openNetworkListener(ctx context.Context, addr string) (stop func(), err error) {
	if s.st == nil {
		return nil, errors.New("network.listen is set but there is no database to keep the hub's identity in")
	}
	if _, _, err := s.NetworkIdentity(ctx); err != nil {
		return nil, fmt.Errorf("network: %w", err)
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("network.listen: %w", err)
	}
	server := &http.Server{
		Handler:           http.MaxBytesHandler(s.NetworkMux(), maxEnvelopeBytes),
		ReadHeaderTimeout: networkReadHeaderTimeout,
		ReadTimeout:       networkReadTimeout,
		WriteTimeout:      networkWriteTimeout,
		IdleTimeout:       networkIdleTimeout,
		MaxHeaderBytes:    networkMaxHeaderBytes,
	}
	s.net.mu.Lock()
	s.net.listenAddress = listener.Addr().String()
	s.net.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.log.Error("network listener stopped", "addr", addr, "err", err)
		}
	}()
	stopped := make(chan struct{})
	var once sync.Once
	stop = func() {
		once.Do(func() {
			close(stopped)
			_ = server.Close()
			<-done
			s.net.mu.Lock()
			s.net.listenAddress = ""
			s.net.mu.Unlock()
		})
	}
	go func() {
		select {
		case <-ctx.Done():
			stop()
		case <-stopped:
		}
	}()
	s.log.Info("network listening for other hubs", "addr", listener.Addr().String())
	return stop, nil
}
