package codegen

import (
	"errors"
	"strings"

	"github.com/prashanth/vishwakarma/internal/graph"
)

// NodeError is a failure to generate one node.
type NodeError struct {
	NodeID string
	Err    error
}

func (e *NodeError) Error() string { return "node " + e.NodeID + ": " + e.Err.Error() }
func (e *NodeError) Unwrap() error { return e.Err }

// Problems lists what kept a project from generating, by node where known.
func Problems(err error) graph.ValidationErrors {
	var invalid graph.ValidationErrors
	if errors.As(err, &invalid) {
		return invalid
	}
	var node *NodeError
	if errors.As(err, &node) {
		return graph.ValidationErrors{{NodeID: node.NodeID, Message: node.Err.Error()}}
	}
	return graph.ValidationErrors{{Message: strings.TrimPrefix(err.Error(), "codegen: ")}}
}
