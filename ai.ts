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

const aiUserId = "ai-user-id";

let aiPresence: nkruntime.Presence = {
	userId: aiUserId,
	sessionId: "",
	username: aiUserId,
	node: "",
}

function aiMessage(code: OpCode, data: ArrayBuffer): nkruntime.MatchMessage {
	return {
		sender: aiPresence,
		persistence: true,
		status: "",
		opCode: code,
		data: data,
		reliable: true,
		receiveTimeMs: Date.now(),
	}
}

// Play a random empty square. The move is queued to be consumed by the next loop run.
function aiTurn(state: State, logger: nkruntime.Logger, nk: nkruntime.Nakama) {
	const empty: number[] = [];
	state.board.forEach((mark, idx) => {
		if(mark === null || mark === Mark.UNDEFINED)
			empty.push(idx);
	});

	if(empty.length === 0)
		return;

	const position = empty[Math.floor(Math.random() * empty.length)];
	state.aiMessage = aiMessage(
		OpCode.MOVE, nk.stringToBinary(JSON.stringify({position: position})));
}
