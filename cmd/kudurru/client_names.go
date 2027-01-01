package main

import (
	"context"
	"log/slog"
	"net/netip"
	"time"

	"github.com/robertherbaugh/kudurru/internal/clientlink"
	"github.com/robertherbaugh/kudurru/internal/clientnames"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/inventory"
	"github.com/robertherbaugh/kudurru/internal/servingbuild"
	"github.com/robertherbaugh/kudurru/internal/stages/identify"
)

func mountReversePTR(cfg config.ReversePTR, stage *identify.Stage) (func(context.Context) error, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	resolver, err := clientnames.New(cfg.Options())
	if err != nil {
		return nil, err
	}
	stage.FallbackHostnames = resolver
	return resolver.Run, nil
}

// newClientLinker returns what links an IPv6 client to its device (D467) and
// the loop that keeps the neighbor table current; both nil when it is off.
func newClientLinker(cfg config.ClientNames, leases clientlink.LeaseSource, logger *slog.Logger) (*clientlink.Linker, func(context.Context) error) {
	if !cfg.LinkIPv6 {
		return nil, nil
	}
	neighbors := clientlink.NewNeighbors(logger)
	return &clientlink.Linker{Neighbors: neighbors, Leases: leases}, neighbors.Run
}

// linkedAddresses is the block page's view of linker: a visitor has no request
// with a captured inventory, so it reads the current one.
func linkedAddresses(linker *clientlink.Linker, current func() *inventory.Snapshot) func(netip.Addr, time.Time) []netip.Addr {
	if linker == nil {
		return nil
	}
	return func(client netip.Addr, at time.Time) []netip.Addr {
		if client.Unmap().Is4() {
			return nil
		}
		return linker.Link(client, current(), at).IPv4
	}
}

// currentInventory returns the inventory of the publication in service, nil
// while there is none.
func (s *servingRuntime) currentInventory() *inventory.Snapshot {
	if s == nil {
		return nil
	}
	lease, err := s.publisher.CaptureHTTP(context.Background())
	if err != nil {
		return nil
	}
	defer lease.Release()
	value, _ := lease.Bundle().Component("inventory")
	if owner, ok := value.(*servingbuild.InventoryOwner); ok && owner != nil {
		return owner.Snapshot
	}
	return nil
}
