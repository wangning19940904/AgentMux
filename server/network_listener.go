package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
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

// startNetwork starts the Agent Network with the server: the listener when
// [network] listen is set, and the retrying of envelopes for other hubs.
func (s *Server) startNetwork(ctx context.Context) error {
	if _, peering := s.networkServices(); peering != nil {
		go peering.Run(ctx)
	}
	_, err := s.startNetworkListener(ctx)
	return err
}

// startNetworkListener opens the network listener. It stops when ctx ends,
// or when stop is called, which waits until it has. It fails loudly: a hub
// that was told to listen and cannot should not start as if it were fine.
func (s *Server) startNetworkListener(ctx context.Context) (stop func(), err error) {
	addr := strings.TrimSpace(s.cfg.Network.Listen)
	if addr == "" {
		return func() {}, nil
	}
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
	stop = func() {
		select {
		case <-stopped:
			return
		default:
			close(stopped)
		}
		_ = server.Close()
		<-done
		s.net.mu.Lock()
		s.net.listenAddress = ""
		s.net.mu.Unlock()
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
