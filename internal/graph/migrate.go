package graph

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// migrate upgrades an older document to the current format before it is decoded
// strictly, so a field that has since been removed is carried over rather than
// rejected as unknown.
func migrate(data []byte, version int) ([]byte, error) {
	if version < 2 {
		return migrateNodeProvider(data)
	}
	return data, nil
}

// migrateNodeProvider moves a node's "provider" into "meta.provider".
//
// Version 1 had both fields, but codegen only ever read the one under meta, so
// a provider set on the node itself was silently dropped from the output.
func migrateNodeProvider(data []byte) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.NewDecoder(bytes.NewReader(data)).Decode(&doc); err != nil {
		return nil, err
	}
	var nodes []map[string]json.RawMessage
	if len(doc["nodes"]) == 0 {
		return data, nil
	}
	if err := json.Unmarshal(doc["nodes"], &nodes); err != nil {
		return nil, fmt.Errorf("nodes: %w", err)
	}

	changed := false
	for i, n := range nodes {
		raw, ok := n["provider"]
		if !ok {
			continue
		}
		changed = true
		delete(n, "provider")

		var provider string
		if err := json.Unmarshal(raw, &provider); err != nil {
			return nil, fmt.Errorf("nodes[%d].provider: %w", i, err)
		}
		if provider == "" {
			continue
		}

		var meta map[string]json.RawMessage
		if len(n["meta"]) > 0 {
			if err := json.Unmarshal(n["meta"], &meta); err != nil {
				return nil, fmt.Errorf("nodes[%d].meta: %w", i, err)
			}
		}
		if meta == nil {
			meta = map[string]json.RawMessage{}
		}
		var existing string
		if len(meta["provider"]) > 0 {
			if err := json.Unmarshal(meta["provider"], &existing); err != nil {
				return nil, fmt.Errorf("nodes[%d].meta.provider: %w", i, err)
			}
		}
		if existing != "" && existing != provider {
			return nil, fmt.Errorf("nodes[%d]: provider %q conflicts with meta.provider %q; keep only meta.provider", i, provider, existing)
		}
		meta["provider"] = raw

		encoded, err := json.Marshal(meta)
		if err != nil {
			return nil, err
		}
		n["meta"] = encoded
	}
	if !changed {
		return data, nil
	}

	encoded, err := json.Marshal(nodes)
	if err != nil {
		return nil, err
	}
	doc["nodes"] = encoded
	return json.Marshal(doc)
}
