package services

import (
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"dylaris-core/store"
)

// Bedrock modes of one address, as stored in bedrock_mode.
const (
	BedrockModeEdge = "edge" // Geyser at Dylaris (Mode A)
	BedrockModeOwn  = "own"  // the customer's own Geyser (Mode B)
)

// BedrockSetting is the three-way Bedrock setting of a stored row: "off",
// "edge" or "own". An own row wins whatever the bool says: a replica that
// predates Mode B may write bedrock=true onto it during a rolling deploy.
func BedrockSetting(bedrock bool, mode string) string {
	switch {
	case mode == BedrockModeOwn:
		return BedrockModeOwn
	case bedrock:
		return BedrockModeEdge
	}
	return "off"
}

// ValidGeyserTarget checks the host:port of a customer's Geyser. A server on a
// BYON node (byonServerUUID set) may only name its own container, mc_<uuid>:
// Geyser runs as a plugin inside the server. A route-only address may name
// anything the link can reach (127.0.0.1 or a LAN host); the link's own
// LINK_ALLOWED_TARGETS still decides at connect time.
func ValidGeyserTarget(target, byonServerUUID string) error {
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		return errors.New("The Geyser address must look like host:port, for example 127.0.0.1:19132.")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return errors.New("The Geyser port must be a number from 1 to 65535.")
	}
	if host == "" || strings.IndexFunc(host, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_' || r == ':')
	}) >= 0 {
		return errors.New("The Geyser host is empty or contains characters a host name cannot have.")
	}
	if byonServerUUID != "" && host != "mc_"+byonServerUUID {
		return fmt.Errorf("On your own node the Geyser must run inside the server, so the address must be mc_%s:<port>.", byonServerUUID)
	}
	return nil
}

// NewMediaKey is a fresh per-address media key (Mode B), 32 random bytes.
func NewMediaKey() ([]byte, error) {
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return nil, fmt.Errorf("media key: %w", err)
	}
	return k, nil
}

// BedrockOwnKey is the hash the edges read for Mode B: domain -> BedrockOwnEntry
// JSON. It is rewritten whole with RouteEditionsKey.
const BedrockOwnKey = "sys:route:bedrock-own"

// BedrockOwnEntry is one field of BedrockOwnKey. Subject names the address for
// metering and key lookup: the server uuid, or LinkRouteBedrockSubject.
type BedrockOwnEntry struct {
	V       int    `json:"v"`
	Subject string `json:"subject"`
	Key     string `json:"key"`
	Target  string `json:"target"`
}

// ServerBedrockMediaKey is the node key of a BYON server's own-Geyser media
// forwarder; its value has the shape of the voice key (serverVoiceEntry).
func ServerBedrockMediaKey(serverUUID string) string {
	return "dylaris:server:" + serverUUID + ":bedrock"
}

// BedrockOwnLookup is the host the media forwarder resolves to find the edges,
// and its region, by the voice rule: an address on one of our domains is its
// own name; an own domain gets our regional name from its stored pointing
// check, so the customer's DNS never steers the relay path. Without a usable
// check it falls back to the domain itself, as LinkVoice does for a row
// with no host. checks is keyed by lower-case domain.
func BedrockOwnLookup(domain string, edges []GatewayEdgeInfo, checks map[string]store.AddressDNSCheck) (host, region string) {
	if region, ok := VoiceRegionFor(domain, edges); ok {
		return domain, region
	}
	if c, ok := checks[strings.ToLower(domain)]; ok && c.Status == "ok" {
		if h, found := VoiceHostFor(c.Region, edges); found {
			return h, c.Region
		}
	}
	return domain, ""
}
