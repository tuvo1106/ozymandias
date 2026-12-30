package config

import (
	"errors"
	"fmt"
	"strings"

	"github.com/tuvo1106/ozymandias/pkg/wire"
)

// ResolveHostname is the one place ozyd and the agent decide their `host` tag: the configured name,
// else lookup's. It returns the name and the normalized tag. A name that cannot be a tag is an
// error: the intake would refuse every self-metric that carries it.
func ResolveHostname(configured string, lookup func() (string, error)) (name, tag string, err error) {
	name = configured
	if name == "" {
		if name, err = lookup(); err != nil {
			return "", "", fmt.Errorf("hostname is not configured and the OS hostname is unavailable: %w", err)
		}
		if name == "" {
			return "", "", errors.New("hostname is not configured and the OS hostname is empty")
		}
	}
	// NormalizeTag keeps spaces and drops a trailing ':', so the tag would not be the name.
	if strings.TrimSpace(name) != name || strings.HasSuffix(name, ":") {
		return "", "", fmt.Errorf("hostname %q has surrounding whitespace or a trailing ':'", name)
	}
	tag, ok := wire.NormalizeTag("host:" + name)
	if !ok {
		return "", "", fmt.Errorf("hostname %q cannot be a host tag (no commas; at most %d bytes as host:<name>)", name, wire.MaxTagLen)
	}
	return name, tag, nil
}

// ValidateHostname is the config-time half of [ResolveHostname]: a
// configured name must make a valid tag, so a typo fails startup with exit 2
// like any other config error. Empty is valid; it means the OS hostname.
func ValidateHostname(h string) error {
	if h == "" {
		return nil
	}
	_, _, err := ResolveHostname(h, nil)
	return err
}
