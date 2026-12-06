---
name: survival-map
description: Extend or adapt the survival-strategy shared map (regions, what each viewer may see, markers, change hints over streams, reconnect). Use when the active context imports context/genres/survival-strategy.md and clients read or follow tiles, bases, and marches that other players change.
---

# The shared map

The compiled reference is `internal/survival/worldmap.go` (pure: regions, visibility, what a view contains) and `worldmap_rpc.go` (reads, markers, streams). Read them first. The invariant this leans on is I12: output is filtered per viewer, published after the commit, and a push is only a hint.

## What exists

| RPC | Does |
| --- | --- |
| `get_region {rx, ry}` | Returns what the caller may see of a region: the tiles in sight (resource, stock, guardian type and tier, whether it is down) and the markers (bases and marches) in sight, as of a time |
| `watch_region {rx, ry}` | Subscribes the caller's socket to the region's change hints. Realtime only, and only for a region that contains a tile within the caller's sight (`regionInSight`): a hint about any other would tell them when things move where they cannot see |
| `unwatch_region {rx, ry}` | Ends the subscription |

The map is cut into square regions of `RegionSize` tiles, and a client reads and watches one at a time.

## Records are read-0

Tiles, markers, and everything else shared are system-owned with read 0, so the storage API shows a client nothing: every read goes through `get_region`, which filters. A **marker** is a copy kept beside the truth, holding only what may ever be shown: a base's position and alliance, or a march's origin, destination, and arrival time. Markers are written in the same commit as the change they reflect (the first base, a dispatch, an attack, an alliance change) and deleted when a march returns. They are written unconditionally: they are derived data, and nothing depends on their version.

## What a viewer sees (the visibility model)

`canSeeMarker` and `canSeeTile`: your own markers and your alliance's are always visible. Anyone else's, and every tile, only within `VisibilityRadius` tiles of your own base (a march is seen if either end is). Two players who both have no alliance are not allies: `buildRegion` and `canSeeMarker` guard that case, because empty equals empty.

**What another player is never shown:** unit counts, heroes, cargo, resources, a fight's seed, an expedition's ID, or an alliance ID. `TestWhatOtherPlayersAreShown` lists the exact fields of `markerView`, `tileView`, and `regionView` and fails if one is added, so showing something new has to be a decision.

## Pushes are hints

A stream message reaches every watcher alike, so it cannot carry anything that depends on who is watching. A push carries the region and a time and nothing else. A client that gets one asks `get_region` again and is shown what it may see. A client that misses one, or reconnects, does the same, because the truth is in storage and not the stream.

The confirmed Nakama facts: a custom stream uses a mode of 100 or above, with `subject` and `subcontext` empty or UUIDs and the region key as the label. Joining needs a live socket session, which an HTTP call does not have, so `watch_region` is a realtime RPC (it fails with a clear error over HTTP). It joins hidden, so other watchers neither see nor are told who is watching. A disconnect removes the subscription, so a reconnecting client calls `watch_region` again and then `get_region`. Pushes are hints, sent after the commit that caused them, by `afterCommit` or a handler's `After`; a failed push is only logged, and a client that misses one catches up the next time it calls `get_region`, because the stream carries no state of its own. Alliance membership is not a push: the group mirror is durable due work (`survival-alliance`).

## Reading markers

After the warm-up window, `get_region` asks the storage index for the region's markers with a flat range query (the index syntax has no grouping). The index fills asynchronously after a start and Nakama offers no way to ask whether it has finished, so for `indexWarmup` after a start the marker collection is scanned instead, which is complete. A region with no markers is a normal state and is not a reason to scan, or any client could force scans by asking for empty regions. A scan that would pass its page limit fails loudly instead of returning a view that is silently short.

Markers are derived data, so a marker the index missed (an index update that failed after a commit is only logged) shows up on the next change to it. A march's marker carries its owner's alliance as of the last time it was written, and the alliance commands rewrite the owner's march markers in the same commit, so a player who leaves is not still shown as an ally.

## Decisions to record

Region size, the visibility radius, whether allies share sight of tiles (here they share only markers), what a march reveals, and fog or scouting if the title wants them. Add scouting as a base-owned report written when a scout resolves, filtered when written so it stays what the player saw.

## Tests to keep passing

Region arithmetic including a map that does not divide evenly; every visibility boundary to the tile; no alliance is not an alliance; the guardian's down time to the second; deterministic order whatever order the markers were read in; and the privacy contract above.

## Done means

- [ ] Every shared record is read-0 and in the `exposure.Register` list.
- [ ] Every client read goes through an RPC using the pure, tested visibility rules (I12).
- [ ] Pushes carry only a region and a time, and are sent after the commit.
- [ ] `watch_region` runs over the socket and joins hidden; reconnect rejoins and refetches.
- [ ] Region size, radius, and what a march reveals are rows in the game document.

An alliance's markers are shown to a member only after the trust period (`viewerOf` in `worldmap.go`, `survival-alliance`); before it, a newcomer sees what a stranger at their position would.
