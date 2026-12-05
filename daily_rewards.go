// Copyright 2020 The Nakama Authors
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
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
)

const (
	rewardCollection     = "reward"
	rewardKeyDaily       = "daily"
	dailyRewardCoins     = 500
	dailyRewardMaxWrites = 3

	notificationCodeDailyReward = 1001
)

// dailyReward is the player's claim record. It is server-writable only, so a
// client cannot reset its own claim time through the storage API.
type dailyReward struct {
	LastClaimUnix int64 `json:"last_claim_unix"`
}

// rpcRewards grants the daily reward at most once per UTC day.
//
// The claim record and the wallet credit commit together in one MultiUpdate.
// The claim write is version-checked ("*" when no record exists yet), so two
// concurrent calls cannot both grant the reward: the loser reloads, sees the
// claim, and returns zero coins. The notification is sent only after the commit;
// a client that misses it can recover the result from its wallet.
func rpcRewards(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, ok := ctx.Value(runtime.RUNTIME_CTX_USER_ID).(string)
	if !ok {
		return "", errNoUserIdFound
	}

	if len(payload) > 0 {
		return "", errNoInputAllowed
	}

	var coins int64
	for attempt := 1; ; attempt++ {
		granted, err := claimDailyReward(ctx, nk, userID, time.Now().UTC())
		if err == nil {
			coins = granted
			break
		}
		if errors.Is(err, runtime.ErrStorageRejectedVersion) && attempt < dailyRewardMaxWrites {
			logger.Debug("Daily reward claim raced with another write, retrying (attempt %d)", attempt)
			continue
		}
		logger.Error("Daily reward claim error: %v", err)
		return "", errInternalError
	}

	if coins > 0 {
		err := nk.NotificationsSend(ctx, []*runtime.NotificationSend{{
			Code:       notificationCodeDailyReward,
			Content:    map[string]interface{}{"coins": coins},
			Persistent: true,
			Sender:     "", // Server sent.
			Subject:    "You've received your daily reward!",
			UserID:     userID,
		}})
		if err != nil {
			// The reward is already committed; failing the RPC would invite a retry.
			logger.Warn("NotificationsSend error after daily reward commit: %v", err)
		}
	}

	out, err := json.Marshal(struct {
		CoinsReceived int64 `json:"coins_received"`
	}{coins})
	if err != nil {
		logger.Error("Marshal error: %v", err)
		return "", errMarshal
	}

	return string(out), nil
}

// claimDailyReward reads the claim record, decides whether a reward is due at
// now, and if so commits the new claim time and the wallet credit atomically.
// It returns the coins granted, or runtime.ErrStorageRejectedVersion (possibly
// wrapped) if another write changed the claim record since it was read.
func claimDailyReward(ctx context.Context, nk runtime.NakamaModule, userID string, now time.Time) (int64, error) {
	objects, err := nk.StorageRead(ctx, []*runtime.StorageRead{{
		Collection: rewardCollection,
		Key:        rewardKeyDaily,
		UserID:     userID,
	}})
	if err != nil {
		return 0, err
	}

	claim := dailyReward{}
	version := "*" // Create only if absent.
	if len(objects) > 0 {
		if err := json.Unmarshal([]byte(objects[0].GetValue()), &claim); err != nil {
			return 0, err
		}
		version = objects[0].GetVersion()
	}

	if !dailyRewardDue(claim.LastClaimUnix, now) {
		return 0, nil
	}

	claim.LastClaimUnix = now.Unix()
	value, err := json.Marshal(claim)
	if err != nil {
		return 0, err
	}

	_, _, err = nk.MultiUpdate(ctx,
		nil,
		[]*runtime.StorageWrite{{
			Collection:      rewardCollection,
			Key:             rewardKeyDaily,
			UserID:          userID,
			Value:           string(value),
			Version:         version,
			PermissionRead:  1, // Owner read.
			PermissionWrite: 0, // No client write.
		}},
		nil,
		[]*runtime.WalletUpdate{{
			UserID:    userID,
			Changeset: map[string]int64{"coins": dailyRewardCoins},
			Metadata:  map[string]interface{}{"reason": "daily_reward", "day": now.Format(time.DateOnly)},
		}},
		true, // Record the change in the wallet ledger.
	)
	if err != nil {
		return 0, err
	}
	return dailyRewardCoins, nil
}

// dailyRewardDue reports whether a claim made at lastClaimUnix leaves a reward
// available at now. Days roll over at midnight UTC.
func dailyRewardDue(lastClaimUnix int64, now time.Time) bool {
	now = now.UTC()
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	return time.Unix(lastClaimUnix, 0).Before(midnight)
}
