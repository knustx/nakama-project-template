package survival

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
)

// The battle match is driven here with a recording dispatcher and hand-made presences. It
// is not a mock of the server: the loop only reaches Nakama to apply a finished fight, and
// these tests stop short of that. Applying is verified against a running server.

type testPresence struct{ user, session string }

func (p testPresence) GetHidden() bool                   { return false }
func (p testPresence) GetPersistence() bool              { return false }
func (p testPresence) GetUsername() string               { return p.user }
func (p testPresence) GetStatus() string                 { return "" }
func (p testPresence) GetReason() runtime.PresenceReason { return 0 }
func (p testPresence) GetUserId() string                 { return p.user }
func (p testPresence) GetSessionId() string              { return p.session }
func (p testPresence) GetNodeId() string                 { return "node" }

type testData struct {
	testPresence
	op   int64
	data []byte
}

func (d testData) GetOpCode() int64      { return d.op }
func (d testData) GetData() []byte       { return d.data }
func (d testData) GetReliable() bool     { return true }
func (d testData) GetReceiveTime() int64 { return 0 }

type sent struct {
	op      int64
	data    []byte
	targets []runtime.Presence
}

type recordingDispatcher struct{ sent []sent }

func (d *recordingDispatcher) BroadcastMessage(op int64, data []byte, to []runtime.Presence, _ runtime.Presence, _ bool) error {
	d.sent = append(d.sent, sent{op, data, to})
	return nil
}
func (d *recordingDispatcher) BroadcastMessageDeferred(op int64, data []byte, to []runtime.Presence, from runtime.Presence, r bool) error {
	return d.BroadcastMessage(op, data, to, from, r)
}
func (d *recordingDispatcher) MatchKick([]runtime.Presence) error { return nil }
func (d *recordingDispatcher) MatchLabelUpdate(string) error      { return nil }

func stance(user, session, s string) testData {
	data, _ := json.Marshal(stanceMessage{Stance: s})
	return testData{testPresence{user, session}, opStance, data}
}

// matchState builds the match's state as MatchInit would, from an engaged encounter.
func matchState(t *testing.T, deadlineFromNow time.Duration) *battleMatchState {
	t.Helper()
	_, enc, rules, _ := engagedScene(t, 8, "")
	enc.UserID = "u1"
	enc.DeadlineUnix = time.Now().Add(deadlineFromNow).Unix()
	enemy, _ := enc.enemy(rules)
	p := enc.party(rules)
	return &battleMatchState{encounter: enc, party: p, enemy: enemy, rules: rules, battle: newBattle(p, enemy, rules)}
}

func loop(m *battleMatch, s *battleMatchState, d *recordingDispatcher, msgs ...runtime.MatchData) interface{} {
	return m.MatchLoop(context.Background(), noopLogger{}, nil, nil, d, 1, s, msgs)
}

func TestBattleMatchJoining(t *testing.T) {
	m := &battleMatch{}
	owner := testPresence{"u1", "s1"}

	t.Run("only the player whose fight it is may join, and on one connection at a time", func(t *testing.T) {
		s := matchState(t, time.Hour)
		if _, ok, _ := m.MatchJoinAttempt(context.Background(), nil, nil, nil, nil, 0, s, testPresence{"someone-else", "x"}, nil); ok {
			t.Fatal("another player must not join")
		}
		if _, ok, _ := m.MatchJoinAttempt(context.Background(), nil, nil, nil, nil, 0, s, owner, nil); !ok {
			t.Fatal("the owner must be able to join")
		}
		s.presence = owner
		if _, ok, _ := m.MatchJoinAttempt(context.Background(), nil, nil, nil, nil, 0, s, testPresence{"u1", "s2"}, nil); ok {
			t.Fatal("a second connection must not take over an open battle")
		}
		if _, ok, _ := m.MatchJoinAttempt(context.Background(), nil, nil, nil, nil, 0, s, owner, nil); !ok {
			t.Fatal("the same connection may rejoin")
		}
	})

	t.Run("joining shows the player the fight as it stands", func(t *testing.T) {
		s, d := matchState(t, time.Hour), &recordingDispatcher{}
		m.MatchJoin(context.Background(), noopLogger{}, nil, nil, d, 0, s, []runtime.Presence{owner})
		if len(d.sent) != 1 || d.sent[0].op != opState || len(d.sent[0].targets) != 1 || d.sent[0].targets[0].GetSessionId() != "s1" {
			t.Fatalf("sent = %+v", d.sent)
		}
		var got battleState
		if err := json.Unmarshal(d.sent[0].data, &got); err != nil || got != s.battle {
			t.Fatalf("state sent = %+v (%v), want %+v", got, err, s.battle)
		}
	})

	t.Run("leaving clears the connection, and only the matching one", func(t *testing.T) {
		s := matchState(t, time.Hour)
		s.presence = owner
		m.MatchLeave(context.Background(), nil, nil, nil, nil, 0, s, []runtime.Presence{testPresence{"u1", "other"}})
		if s.presence == nil {
			t.Fatal("a different connection leaving must not clear the player's")
		}
		m.MatchLeave(context.Background(), nil, nil, nil, nil, 0, s, []runtime.Presence{owner})
		if s.presence != nil {
			t.Fatal("the player's own connection leaving must clear it")
		}
	})
}

func TestBattleMatchLoop(t *testing.T) {
	m := &battleMatch{}
	owner := testPresence{"u1", "s1"}
	joined := func(t *testing.T) *battleMatchState {
		s := matchState(t, time.Hour)
		s.presence = owner
		return s
	}

	t.Run("a stance advances the fight one round and tells the player", func(t *testing.T) {
		s, d := joined(t), &recordingDispatcher{}
		if out := loop(m, s, d, stance("u1", "s1", stanceGuard)); out == nil {
			t.Fatal("the match must go on")
		}
		if s.battle.Round != 1 || len(d.sent) != 1 || d.sent[0].op != opState {
			t.Fatalf("round %d, sent %+v", s.battle.Round, d.sent)
		}
		var got battleState
		_ = json.Unmarshal(d.sent[0].data, &got)
		if got != s.battle {
			t.Fatalf("player was told %+v, state is %+v", got, s.battle)
		}
		want := battleRound(newBattle(s.party, s.enemy, s.rules), s.party, s.enemy, stanceGuard, s.encounter.Seed, s.rules)
		if s.battle != want {
			t.Fatalf("the match played %+v, the pure round gives %+v", s.battle, want)
		}
	})

	t.Run("only one move is taken a tick", func(t *testing.T) {
		s, d := joined(t), &recordingDispatcher{}
		loop(m, s, d, stance("u1", "s1", stanceGuard), stance("u1", "s1", stanceAssault), stance("u1", "s1", stanceAssault))
		if s.battle.Round != 1 || len(d.sent) != 1 {
			t.Fatalf("round %d after three messages in one tick", s.battle.Round)
		}
	})

	t.Run("anything but a valid stance from the player is ignored", func(t *testing.T) {
		s, d := joined(t), &recordingDispatcher{}
		bad, _ := json.Marshal(stanceMessage{Stance: "dance"})
		loop(m, s, d,
			stance("someone-else", "x", stanceAssault),                             // not the player
			testData{testPresence{"u1", "s1"}, 99, []byte(`{"stance":"assault"}`)}, // wrong op code
			testData{testPresence{"u1", "s1"}, opStance, bad},                      // invalid stance
			testData{testPresence{"u1", "s1"}, opStance, []byte(`not json`)},       // garbage
		)
		if s.battle.Round != 0 || len(d.sent) != 0 {
			t.Fatalf("round %d, sent %d: junk must change nothing", s.battle.Round, len(d.sent))
		}
		// And a valid move still works after the junk.
		loop(m, s, d, stance("u1", "s1", stanceAssault))
		if s.battle.Round != 1 {
			t.Fatal("a valid move after junk must be played")
		}
	})

	t.Run("a message from nobody is ignored when the player has not joined", func(t *testing.T) {
		s, d := matchState(t, time.Hour), &recordingDispatcher{}
		loop(m, s, d, stance("u1", "s1", stanceAssault))
		if s.battle.Round != 0 {
			t.Fatal("a move before joining must not be played")
		}
	})

	t.Run("the match ends when the encounter's time is up", func(t *testing.T) {
		s := matchState(t, -time.Second)
		s.presence = owner
		if out := loop(m, s, &recordingDispatcher{}, stance("u1", "s1", stanceAssault)); out != nil {
			t.Fatal("a match past its deadline must end, leaving the fight to the timeout")
		}
		if s.battle.Round != 0 {
			t.Fatal("no move may be played after the deadline")
		}
	})

	t.Run("a match nobody joins closes itself", func(t *testing.T) {
		s, d := matchState(t, time.Hour), &recordingDispatcher{}
		for i := 0; i < battleIdleTicks; i++ {
			if out := loop(m, s, d); out == nil {
				t.Fatalf("closed after only %d idle ticks", i+1)
			}
		}
		if out := loop(m, s, d); out != nil {
			t.Fatal("must close once the idle limit is passed")
		}
	})

	t.Run("a player who joins resets the idle count", func(t *testing.T) {
		s, d := matchState(t, time.Hour), &recordingDispatcher{}
		for i := 0; i < battleIdleTicks-1; i++ {
			loop(m, s, d)
		}
		m.MatchJoin(context.Background(), noopLogger{}, nil, nil, d, 0, s, []runtime.Presence{owner})
		if s.idleTicks != 0 {
			t.Fatalf("idle ticks = %d after joining", s.idleTicks)
		}
	})
}

// noopLogger satisfies runtime.Logger for tests that never need its output.
type noopLogger struct{}

func (noopLogger) Debug(string, ...interface{})                     {}
func (noopLogger) Info(string, ...interface{})                      {}
func (noopLogger) Warn(string, ...interface{})                      {}
func (noopLogger) Error(string, ...interface{})                     {}
func (noopLogger) WithField(string, interface{}) runtime.Logger     { return noopLogger{} }
func (noopLogger) WithFields(map[string]interface{}) runtime.Logger { return noopLogger{} }
func (noopLogger) Fields() map[string]interface{}                   { return nil }
