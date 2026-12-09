package config

import (
	"fmt"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Tokens is a token count that accepts an optional K or M suffix.
type Tokens int

// ParseTokens parses a token count such as 64000, 64K or 2M.
func ParseTokens(value string) (Tokens, error) {
	text := strings.ToUpper(strings.TrimSpace(value))
	if text == "" {
		return 0, nil
	}
	multiplier := 1
	switch {
	case strings.HasSuffix(text, "K"):
		multiplier = 1000
		text = strings.TrimSuffix(text, "K")
	case strings.HasSuffix(text, "M"):
		multiplier = 1000000
		text = strings.TrimSuffix(text, "M")
	}
	number, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil || number < 0 {
		return 0, fmt.Errorf("invalid token count %q", value)
	}

	return Tokens(number * multiplier), nil
}

func (t *Tokens) UnmarshalYAML(value *yaml.Node) error {
	parsed, err := ParseTokens(value.Value)
	if err != nil {
		return err
	}
	*t = parsed

	return nil
}

func (t Tokens) String() string {
	return strconv.Itoa(int(t))
}

// Set implements flag.Value.
func (t *Tokens) Set(value string) error {
	parsed, err := ParseTokens(value)
	if err != nil {
		return err
	}
	*t = parsed

	return nil
}
