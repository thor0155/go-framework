// Package presence tracks which sessions are online and which groups they
// joined, across all nodes.
package presence

import (
	"context"
	"time"
)

// Member describes one session of a group or identity.
type Member struct {
	SessionID   string    `msgpack:"s"`
	Identity    string    `msgpack:"i"`
	Node        string    `msgpack:"n"`
	ConnectedAt time.Time `msgpack:"c"`
	JoinedAt    time.Time `msgpack:"j"`
}

type Presence interface {
	Name() string
	// Start begins node heartbeats. nodeID identifies this process.
	Start(ctx context.Context, nodeID string) error
	// Open prepares read-only use (GroupMembers, Sessions) without joining
	// the cluster: no heartbeat, no node entry. Used by realtime.ClusterClient.
	// Call either Start or Open, not both.
	Open(ctx context.Context) error

	// JoinGroup adds a member to a group.
	JoinGroup(ctx context.Context, group string, m Member) error
	// LeaveGroup removes a session from a group.
	LeaveGroup(ctx context.Context, group string, sessionID string) error
	// GroupMembers lists live members of a group (members of dead nodes are dropped).
	GroupMembers(ctx context.Context, group string) ([]Member, error)

	// Bind records that a session belongs to an identity.
	Bind(ctx context.Context, m Member) error
	// Unbind removes a session from an identity.
	Unbind(ctx context.Context, identity string, sessionID string) error
	// Sessions lists live sessions of an identity.
	Sessions(ctx context.Context, identity string) ([]Member, error)

	// Close removes every entry owned by this node and stops heartbeats.
	Close(ctx context.Context) error
}
