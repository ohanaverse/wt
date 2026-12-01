# TUI — notes for `wt/internal/tui`

`internal/tui` is the Bubble Tea shell (`tea.WithAltScreen()`): worktree → agent+command → model picker → launch, plus catalog, starting, launching and replace-confirm screens (every model comes from the model server); a picker is skipped when its selection is resolved.

- **A view fits the terminal** (`internal/tuilayout`): every bubbles list screen renders through a `listFrame`, sized only by `fitTo` in `Update`; the worktree picker's row list is sized by `fitLists`, fits its row table (`rowtable.go` over `tuilayout.Columns`) to its width every frame and lays itself out with blank filler pinning the footer to the last terminal line (`TestEveryListPhaseFitsTheTerminal` covers both).
- **The update goroutine never waits**: every model-server call (catalog, resolve, start job, launch prep) runs in a command.
- **A start is a job on the model server** (`remote_start.go`): its screen shows the job's step; ctrl+c detaches, `c` cancels the job.
- **A slot-profile launch prepares behind the launching screen** (`beginRemoteSlotLaunch`); no route is written and no proxy restarted.
- **A model table is priced once, when built** (`modelrows.go`): read `tableRow.price()`/`timePriced()`, never `Model.Cost`'s flat fields or a clock.
- **TIER's score orders the picker's model rows** (by the wire's `score_sort` as a float, descending, within the alias, running-local and other bands; ties and family borrowing as before) but is never routed on, and the cell is the scorer's `score_display`, right-aligned, shown verbatim. A scores file that is missing, unreadable or unusable scores nothing (every cell `-`; when the table must narrow, an all-dash TIER column is the first to go) and is never an error: the reason (`scores.problem` of the catalog, including a catalog-version mismatch that keeps the scores) ends the highlighted row's mode line as `scores: <problem>` when it fits, and `wt-model model list` prints it on the host.
- **The default-window note is printed after the launch gate** (`noteAfterGate`, #780): `runLaunch`'s twin for single-model (`launchWindowNote`, through `profileResolver`) and slot-profile launches (`agents.SlotLaunchWindowNote`); stderr is not the user's while the alt screen is up and a declined launch says nothing, so it is not queued in `pendingRouteNotes`. Change it with `runLaunch`/`slot_launch.go` together.
- A test that sets state by hand goes through `Update` before reading `View()`.

> **TTY required.** `WithAltScreen` opens `/dev/tty`; from a pipe/CI it fails with `could not open a new TTY`. Flag paths (`--version`) skip the TUI; `-W`/`--cwd` need a TTY when `-A` or `-M` is omitted. A launch warning's question is asked only on a terminal; with no TTY the warnings print and the launch proceeds (nothing is refused, and a new name is still created and announced).

Read [docs/internals/tui.md](../../docs/internals/tui.md) before changing layout, start-on-select, or the model table.
