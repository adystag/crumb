// Package config loads and validates Crumb's JSONC configuration file.
package config

import "errors"

// ErrInvalid indicates a configuration file has invalid JSONC syntax or fails validation.
var ErrInvalid = errors.New("invalid config")

// StripJSONC strips // line comments, /* */ block comments, and trailing commas
// before } or ] while preserving comment-like sequences inside JSON string literals.
func StripJSONC(src []byte) ([]byte, error) {
	noComments, err := stripComments(src)
	if err != nil {
		return nil, err
	}
	return stripTrailingCommas(noComments), nil
}

func stripComments(src []byte) ([]byte, error) {
	out := make([]byte, 0, len(src))
	inString := false
	escaped := false

	for i := 0; i < len(src); i++ {
		b := src[i]
		if inString {
			out = append(out, b)
			if escaped {
				escaped = false
				continue
			}
			if b == '\\' {
				escaped = true
				continue
			}
			if b == '"' {
				inString = false
			}
			continue
		}

		if b == '"' {
			inString = true
			out = append(out, b)
			continue
		}

		if b == '/' && i+1 < len(src) {
			next := src[i+1]
			if next == '/' {
				i += 2
				for i < len(src) && src[i] != '\n' {
					i++
				}
				if i < len(src) && src[i] == '\n' {
					out = append(out, '\n')
				}
				continue
			}
			if next == '*' {
				i += 2
				closed := false
				for i < len(src) {
					if src[i] == '*' && i+1 < len(src) && src[i+1] == '/' {
						i++
						closed = true
						break
					}
					if src[i] == '\n' {
						out = append(out, '\n')
					}
					i++
				}
				if !closed {
					return nil, errors.New("unterminated block comment")
				}
				out = append(out, ' ')
				continue
			}
		}

		out = append(out, b)
	}

	return out, nil
}

func stripTrailingCommas(src []byte) []byte {
	out := make([]byte, 0, len(src))
	inString := false
	escaped := false

	for i := 0; i < len(src); i++ {
		b := src[i]
		if inString {
			out = append(out, b)
			if escaped {
				escaped = false
				continue
			}
			if b == '\\' {
				escaped = true
				continue
			}
			if b == '"' {
				inString = false
			}
			continue
		}

		if b == '"' {
			inString = true
			out = append(out, b)
			continue
		}

		if b == ',' {
			j := i + 1
			for j < len(src) && isJSONSpace(src[j]) {
				j++
			}
			if j < len(src) && (src[j] == '}' || src[j] == ']') {
				continue
			}
		}

		out = append(out, b)
	}

	return out
}

func isJSONSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}
