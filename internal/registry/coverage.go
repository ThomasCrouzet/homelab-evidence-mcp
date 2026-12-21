package registry

import (
	"bytes"
	"encoding/json"
	"regexp"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

var kindNameRegexp = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// Coverage shows which source kinds a service binds. It holds one flag for
// every registered kind, so a new kind appears without a change here.
type Coverage struct {
	order   []evidence.SourceKind
	present map[evidence.SourceKind]bool
}

// NewCoverage builds the coverage of one service in catalog order.
func NewCoverage(cat *Catalog, bindings []evidence.SourceKind) Coverage {
	bound := make(map[evidence.SourceKind]bool, len(bindings))
	for _, kind := range bindings {
		bound[kind] = true
	}
	coverage := Coverage{
		order:   make([]evidence.SourceKind, 0, len(cat.kinds)),
		present: make(map[evidence.SourceKind]bool, len(cat.kinds)),
	}
	for _, kind := range cat.kinds {
		coverage.order = append(coverage.order, kind.Name)
		coverage.present[kind.Name] = bound[kind.Name]
	}
	return coverage
}

// Has reports whether the service binds a kind.
func (c Coverage) Has(kind evidence.SourceKind) bool { return c.present[kind] }

// MarshalJSON writes the flags in catalog order. The order and the key set of
// the registered kinds stay stable, so existing output does not change.
func (c Coverage) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for index, kind := range c.order {
		if index > 0 {
			buf.WriteByte(',')
		}
		key, err := json.Marshal(string(kind))
		if err != nil {
			return nil, err
		}
		buf.Write(key)
		buf.WriteByte(':')
		if c.present[kind] {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}
