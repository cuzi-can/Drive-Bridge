package main

import "tailscale.com/net/netmon"

func setDefaultInterface(n string) { netmon.UpdateLastKnownDefaultRouteInterface(n) }
