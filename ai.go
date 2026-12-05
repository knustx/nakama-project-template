// Copyright 2023 The Nakama Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"fmt"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
	"github.com/knustx/nakama-project-template/api"
)

const aiUserId = "ai-user-id"

var aiPresenceObj = &aiPresence{}

var _ runtime.Presence = (*aiPresence)(nil)
var _ runtime.MatchData = (*aiMatchData)(nil)

type aiPresence struct{}
type aiMatchData struct {
	opCode api.OpCode
	data   []byte
	*aiPresence
}

func (ap *aiPresence) GetHidden() bool {
	return false
}

func (ap *aiPresence) GetPersistence() bool {
	return false
}

func (ap *aiPresence) GetUsername() string {
	return "ai-player"
}

func (ap *aiPresence) GetStatus() string {
	return ""
}

func (ap *aiPresence) GetReason() runtime.PresenceReason {
	return runtime.PresenceReasonUnknown
}

func (ap *aiPresence) GetUserId() string {
	return aiUserId
}

func (ap *aiPresence) GetSessionId() string {
	return ""
}

func (ap *aiPresence) GetNodeId() string {
	return ""
}

func (amd *aiMatchData) GetOpCode() int64 {
	return int64(amd.opCode)
}

func (amd *aiMatchData) GetData() []byte {
	return amd.data
}

func (amd *aiMatchData) GetReliable() bool {
	return true
}

func (amd *aiMatchData) GetReceiveTime() int64 {
	return time.Now().UTC().Unix()
}

// aiTurn plays a random empty square. It appends the move to s.messages to be consumed by the next loop run.
func (m *MatchHandler) aiTurn(s *MatchState) error {
	empty := make([]int, 0, len(s.board))
	for i, mark := range s.board {
		if mark == api.Mark_MARK_UNSPECIFIED {
			empty = append(empty, i)
		}
	}
	if len(empty) == 0 {
		return nil
	}

	position := empty[s.random.Intn(len(empty))]                              // a board index, 0-8
	rawMove, err := m.marshaler.Marshal(&api.Move{Position: int32(position)}) //nolint:gosec // G115: position is a board index and cannot overflow int32
	if err != nil {
		return fmt.Errorf("failed to marshal AI move: %w", err)
	}

	select {
	case s.messages <- &aiMatchData{
		opCode:     api.OpCode_OPCODE_MOVE,
		data:       rawMove,
		aiPresence: aiPresenceObj,
	}:
	default:
		// A move is already waiting to be applied.
	}

	return nil
}
