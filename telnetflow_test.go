package main

import "testing"

func TestResolveTelnetStockRoute(t *testing.T) {
	if got := resolveTelnetStockRoute(false, 0); got != telnetStockRouteNormal {
		t.Fatalf("non-stock Telnet should use normal flow, got %v", got)
	}
	if got := resolveTelnetStockRoute(false, 3); got != telnetStockRouteNormal {
		t.Fatalf("non-stock Telnet with manual board should still use normal flow, got %v", got)
	}
	if got := resolveTelnetStockRoute(true, 0); got != telnetStockRouteNeedManualBoard {
		t.Fatalf("stock Telnet without manual board must require manual selection, got %v", got)
	}
	if got := resolveTelnetStockRoute(true, -1); got != telnetStockRouteNeedManualBoard {
		t.Fatalf("stock Telnet with invalid manual board index must require manual selection, got %v", got)
	}
	if got := resolveTelnetStockRoute(true, 1); got != telnetStockRouteStockFlash {
		t.Fatalf("stock Telnet with manual board should route to stock flash, got %v", got)
	}
}
