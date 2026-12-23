package outbox

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestScopeRefusesOtherTopics(t *testing.T) {
	db, s := newTable(t)
	mail := s.Scope("mail.send", "mail.bounce")
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := mail.Add(tx, "mail.send", []byte("{}")); err != nil {
			return err
		}
		assert.Error(t, mail.Add(tx, "round.settled", []byte("{}")), "a scope refuses a topic it does not name")
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"mail.send"}, pending(t, db, s))
	assert.Equal(t, []string{"mail.send", "mail.bounce"}, mail.Topics())
	assert.Nil(t, s.Topics(), "the whole table has no topics")
	assert.Equal(t, s.Table(), mail.Table(), "a scope keeps the table")
}

func TestScopePanicsWithoutTopicsOrOnAScope(t *testing.T) {
	for name, f := range map[string]func(){
		"no topics":      func() { NewStore("", nil).Scope() },
		"scope of scope": func() { NewStore("", nil).Scope("a").Scope("a") },
	} {
		t.Run(name, func(t *testing.T) { assert.Panics(t, f) })
	}
}

func TestScopedWorkersSplitTopics(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "mail", "event.a", "sms", "event.b", "mail")
	mail, events := &recorder{ok: -1}, &recorder{ok: -1}
	newWorker(t, db, s.Scope("mail"), Config{}, mail).Drain(context.Background())
	newWorker(t, db, s.Scope("event.a", "event.b"), Config{}, events).Drain(context.Background())
	assert.Equal(t, []string{"mail", "mail"}, mail.seen, "mail worker")
	assert.Equal(t, []string{"event.a", "event.b"}, events.seen, "event worker")
	assert.Equal(t, []string{"sms"}, pending(t, db, s), "in no scope")
}

// A scope stuck on more messages than a batch holds must not hold back
// another.
func TestAStuckScopeDoesNotHoldBackOthers(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "mail", "mail", "mail", "mail", "event")
	stuck := &recorder{ok: 0, err: errors.New("smtp down")}
	events := &recorder{ok: -1}
	newWorker(t, db, s.Scope("mail"), Config{BatchSize: 2}, stuck).Drain(context.Background())
	newWorker(t, db, s.Scope("event"), Config{BatchSize: 2}, events).Drain(context.Background())
	assert.Equal(t, []string{"event"}, events.seen)
	assert.Equal(t, []string{"mail", "mail", "mail", "mail"}, pending(t, db, s))
}

func TestScopedPurgeDeletesOnlyItsTopics(t *testing.T) {
	db, s := newTable(t)
	add(t, db, s, "mail", "event")
	require.NoError(t, db.Table(s.Table()).Where("1 = 1").Update("published_at", time.Now().Add(-8*24*time.Hour)).Error)
	n, err := newWorker(t, db, s.Scope("mail"), Config{}, &recorder{ok: -1}).Purge(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	var left []string
	require.NoError(t, db.Table(s.Table()).Pluck("topic", &left).Error)
	assert.Equal(t, []string{"event"}, left)
}

func TestWorkerNamesItsScope(t *testing.T) {
	db, s := newTable(t)
	h := &recorder{ok: -1}
	assert.Equal(t, "outbox-worker", newWorker(t, db, s, Config{}, h).Name(), "whole table")
	assert.Contains(t, newWorker(t, db, s.Scope("a", "b"), Config{}, h).Name(), "a,b", "a scope")
}
