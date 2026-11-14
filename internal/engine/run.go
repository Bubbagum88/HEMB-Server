package engine

import "github.com/Bubbagum88/hemb-server/catalog"

// ProbeFor picks how to test a provider's endpoint from its protocol.
func ProbeFor(ep catalog.Endpoint) catalog.Step {
	s := catalog.Step{Verb: "test", Host: "{provider.host}", Port: "{provider.port}", Path: ep.Path}
	switch ep.Protocol {
	case "wyoming", "mqtt", "http", "esphome":
		s.Probe = ep.Protocol
	case "jellyfin", "caldav", "music-assistant", "ha-websocket":
		s.Probe = "http"
	default:
		s.Probe = "tcp"
	}
	return s
}
