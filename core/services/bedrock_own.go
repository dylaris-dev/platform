package services

import (
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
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
