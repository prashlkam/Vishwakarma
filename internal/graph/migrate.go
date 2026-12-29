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
	var err error
	if version < 2 {
		if data, err = migrateNodeProvider(data); err != nil {
			return nil, err
		}
	}
	if version < 3 {
		return migrateModuleVersion(data)
	}
	return data, nil
}

// migrateModuleVersion moves a module's "version" out of its attributes, where
// it sat among the module's inputs. One that is not a plain string stays, since
// only an attribute can hold an expression.
func migrateModuleVersion(data []byte) ([]byte, error) {
	return migrateNodes(data, func(n map[string]json.RawMessage) (bool, error) {
		var kind NodeKind
		if len(n["kind"]) > 0 {
			if err := json.Unmarshal(n["kind"], &kind); err != nil {
				return false, fmt.Errorf("kind: %w", err)
			}
		}
		if kind != KindModule || len(n["attributes"]) == 0 {
			return false, nil
		}
		var attrs map[string]json.RawMessage
		if err := json.Unmarshal(n["attributes"], &attrs); err != nil {
			return false, fmt.Errorf("attributes: %w", err)
		}
		var v Value
		if len(attrs["version"]) == 0 {
			return false, nil
		}
		if err := json.Unmarshal(attrs["version"], &v); err != nil {
			return false, fmt.Errorf("attributes.version: %w", err)
		}
		var text string
		if v.Kind != ValueLiteral || json.Unmarshal(v.Literal, &text) != nil || text == "" {
			return false, nil
		}
		n["version"] = v.Literal
		delete(attrs, "version")
		encoded, err := json.Marshal(attrs)
		if err != nil {
			return false, err
		}
		n["attributes"] = encoded
		return true, nil
	})
}

// migrateNodeProvider moves a node's "provider" into "meta.provider".
//
// Version 1 had both fields, but codegen only ever read the one under meta, so
// a provider set on the node itself was silently dropped from the output.
func migrateNodeProvider(data []byte) ([]byte, error) {
	return migrateNodes(data, func(n map[string]json.RawMessage) (bool, error) {
		raw, ok := n["provider"]
		if !ok {
			return false, nil
		}
		delete(n, "provider")

		var provider string
		if err := json.Unmarshal(raw, &provider); err != nil {
			return false, fmt.Errorf("provider: %w", err)
		}
		if provider == "" {
			return true, nil
		}

		var meta map[string]json.RawMessage
		if len(n["meta"]) > 0 {
			if err := json.Unmarshal(n["meta"], &meta); err != nil {
				return false, fmt.Errorf("meta: %w", err)
			}
		}
		if meta == nil {
			meta = map[string]json.RawMessage{}
		}
		var existing string
		if len(meta["provider"]) > 0 {
			if err := json.Unmarshal(meta["provider"], &existing); err != nil {
				return false, fmt.Errorf("meta.provider: %w", err)
			}
		}
		if existing != "" && existing != provider {
			return false, fmt.Errorf("provider %q conflicts with meta.provider %q; keep only meta.provider", provider, existing)
		}
		meta["provider"] = raw

		encoded, err := json.Marshal(meta)
		if err != nil {
			return false, err
		}
		n["meta"] = encoded
		return true, nil
	})
}

// migrateNodes applies a change to each node, which reports whether it did
// anything. The document is left as it was if none did.
func migrateNodes(data []byte, change func(n map[string]json.RawMessage) (bool, error)) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.NewDecoder(bytes.NewReader(data)).Decode(&doc); err != nil {
		return nil, err
	}
	if len(doc["nodes"]) == 0 {
		return data, nil
	}
	var nodes []map[string]json.RawMessage
	if err := json.Unmarshal(doc["nodes"], &nodes); err != nil {
		return nil, fmt.Errorf("nodes: %w", err)
	}
	changed := false
	for i, n := range nodes {
		did, err := change(n)
		if err != nil {
			return nil, fmt.Errorf("nodes[%d]: %w", i, err)
		}
		changed = changed || did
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
