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
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/knustx/nakama-project-template/internal/deposit"
	"github.com/knustx/nakama-project-template/internal/duework"
	"github.com/knustx/nakama-project-template/internal/exposure"
	"github.com/knustx/nakama-project-template/internal/receipt"
	"github.com/knustx/nakama-project-template/internal/rpcutil"
	"github.com/knustx/nakama-project-template/internal/survival"
)

// The standard client errors live in internal/rpcutil so every package shares them.
var (
	errInternalError  = rpcutil.ErrInternal
	errMarshal        = rpcutil.ErrMarshal
	errNoInputAllowed = rpcutil.ErrNoInputAllowed
	errNoUserIdFound  = rpcutil.ErrNoUserID
	errUnmarshal      = runtime.NewError("cannot unmarshal type", 13) // INTERNAL
)

const (
	rpcIdRewards   = "rewards"
	rpcIdFindMatch = "find_match"
)

// noinspection GoUnusedExportedFunction
func InitModule(
	ctx context.Context,
	logger runtime.Logger,
	db *sql.DB,
	nk runtime.NakamaModule,
	initializer runtime.Initializer,
) error {
	initStart := time.Now()

	marshaler := &protojson.MarshalOptions{
		UseEnumNumbers: true,
	}
	unmarshaler := &protojson.UnmarshalOptions{
		DiscardUnknown: false,
	}

	if err := initializer.RegisterRpc(rpcIdRewards, rpcRewards); err != nil {
		return err
	}

	if err := initializer.RegisterRpc(rpcIdFindMatch, rpcFindMatch(marshaler, unmarshaler)); err != nil {
		return err
	}

	if err := initializer.RegisterMatch(moduleName, func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule) (runtime.Match, error) {
		return &MatchHandler{
			marshaler:   marshaler,
			unmarshaler: unmarshaler,
		}, nil
	}); err != nil {
		return err
	}

	if err := registerSessionEvents(nk, initializer); err != nil {
		return err
	}

	// The tuning profile for the survival genre, from the server's runtime environment. Unset
	// is the shipped numbers. A mistyped name stops startup, so a typo can never quietly run
	// the real numbers (or the smoke ones).
	env, _ := ctx.Value(runtime.RUNTIME_CTX_ENV).(map[string]string)
	if err := survival.UseProfile(env["SURVIVAL_TUNING"]); err != nil {
		return err
	}
	if name := env["SURVIVAL_TUNING"]; name != "" {
		logger.Warn("Survival tuning profile %q is active: not for production.", name)
	}

	// The reference deposit command, and the survival genre's RPCs.
	worker := duework.New()
	if err := deposit.Register(initializer, worker); err != nil {
		return err
	}
	if err := survival.Register(initializer, worker); err != nil {
		return err
	}

	// Every collection only the server writes. Add a game's own collections here.
	serverOwned := append([]string{rewardCollection, presenceCollection, receipt.Collection, deposit.Collection, duework.Collection}, survival.Collections()...)
	if err := exposure.Register(initializer, serverOwned...); err != nil {
		return err
	}

	// Last: the worker, once every kind has a handler. Its first pass applies anything
	// that came due while the server was stopped.
	if err := worker.Register(logger, nk, initializer); err != nil {
		return err
	}

	logger.Info("Plugin loaded in '%d' msec.", time.Since(initStart).Milliseconds())
	return nil
}
