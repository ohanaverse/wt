# The scores file (`scores.toml`, schema 1)

A **scores file** is how a scorer tells wt what it thinks of each model, as
guidance: a short cell for the picker (`S44`), a number to sort by, a label and
a one-line summary. wt only reads the file. It never writes it, computes a
score, or routes a request on one, and a missing or broken file costs wt
nothing but the scores.

This page is the specification of the file for the author of a scorer.
`modeltiers` is the scorer wt ships with (it writes the file in a run), but any
program that writes this format works the same way. The parser is
`wt/internal/scores`; the fixture
[`docs/contracts/scores.sample.toml`](../../docs/contracts/scores.sample.toml)
is the file modeltiers' writer must reproduce over its test fixtures (checked
by the writer's tests once the stack's last PR flips it), and wt's tests read
it, so the format cannot change in one place only.

## Where wt reads it

The first of these that names a file:

1. the environment variable `WT_SCORES_FILE`;
2. `file` in the `[scoring]` table of the wt-model home's `config.toml`
   (`/Users/user_name/.config/wt-model/config.toml`; see
   [wt-model-server.md](wt-model-server.md));
3. `$XDG_CONFIG_HOME/local-ai/scores.toml`, when `XDG_CONFIG_HOME` is set and
   not empty;
4. `/Users/user_name/.config/local-ai/scores.toml`.

`MODELTIERS_OUT` is modeltiers' own setting for where it writes. wt does not
read it; point wt at the same file with one of the four above.

The file is read on the host that runs `wt-model` (the model server), not on a
session machine.

## Trust

- The file is the user's own: wt asks for no particular owner or mode.
- A URL in the file is text. wt never opens one.
- `scorer` is a label to show, not an authority: nothing is granted to a file
  because of the name it gives itself.
- Every string wt takes from the file reaches a screen only if it is
  printable text within its cap. Control characters and over-long strings drop
  the entry (or the header value) with a note. Invalid UTF-8 anywhere is not
  valid TOML: it rejects the whole file (`scores file is not valid TOML`), not
  one entry.
- The file is read to at most 16 MiB; a larger one, a special file (a named
  pipe, a device) and a directory are refused without being read.

### Limits

What a hostile or broken file can make wt do is bounded:

| limit | value | what happens past it |
|---|---|---|
| file size | 16 MiB | `scores file is over 16 MiB`, no scores |
| open brackets and braces at once | 64 | `scores file is not valid TOML`, no scores |
| dots in one key (a run of dots with no `=`, `,`, bracket, brace or newline between) | 16 | `scores file is not valid TOML`, no scores. A one-line array of floats is fine; a dotted key of 18 parts is not |
| entries | 5000 | the rest are ignored, one note counts them |
| stale sources listed | 64 | the rest are ignored, one note counts them |
| notes | 20 | one last line counts the others |
| `identity_name`, `identity_family` | 80 characters | the entry is dropped |
| `display`, `label`, `summary` | 12, 24, 120 characters | the entry is dropped |
| `scorer_version`, `catalog_version`, a source name | 40 characters | the value is ignored (a source: skipped) with a note |

A file a scorer writes stays far under all of them (the shipped catalog has a
few dozen identities).

## Top-level keys

| key | type | required | rule |
|---|---|---|---|
| `schema` | integer | yes | must be `1`. Absent or not an integer, or any other number: no scores at all |
| `scorer` | string | yes | `[a-z0-9._-]{1,40}`. Absent (the note says `scorer is missing`) or anything else (`scorer is not a valid label`): ignored with a note, and the scores stay usable with no scorer name to show |
| `scorer_version` | string | no | at most 40 printable characters. Otherwise ignored with a note |
| `generated_at` | RFC 3339 time | yes | a TOML datetime or an RFC 3339 string, with an offset (or `Z`), shown in UTC. A local datetime, a bare date or time, a string without an offset, an instant past year 9999 UTC or anything else invalid (`generated_at is not an RFC 3339 time`), or absent (`generated_at is missing`): a note, and no generated time |
| `catalog_version` | string | no | the `version` of the identity catalog the scorer joined against; at most 40 printable characters. A value that differs from wt's catalog is a `Problem` that keeps the scores (see the join) |
| `[sources.<name>]` | table | no | one per data source; `status = "ok"` means fresh, any other status (or none) marks the source stale, and the first 64 stale ones (by name) are listed. wt reads only `status`; an empty name, a name over 40 characters or one that is not printable is skipped with a note |
| `[[models]]` | array of tables | yes | the entries below, the first 5000 of them. A file with no usable entry gives no scores |

Unknown keys and tables are ignored at every level. A scorer may keep private
tables of its own (modeltiers writes `[inventory]`, `[alignment]`,
`[[candidates]]`, `[[unmatched]]` and `[[unresolved]]`); wt does not read them.

## Entry keys (`[[models]]`)

| key | type | required | rule |
|---|---|---|---|
| `identity_name` | string | yes | the identity catalog's canonical model name; at most 80 printable characters; the join key. Empty, missing or not printable drops the entry |
| `identity_family` | string | no | the catalog's family for that identity; at most 80 printable characters. A value that differs from the catalog's is a note and the entry is still used |
| `display` | string | yes | 1 to 12 printable characters with no leading or trailing space, the table cell (`S44`). `"-"` means the model is listed but not scored. Anything else drops the entry |
| `sort` | number | no | a finite number (an integer counts), higher sorts first. Absent, non-numeric, `nan` or `inf` on a scored entry: the entry is kept, shows its `display`, sorts last, and costs one note (one exception: a `display` with no digit in it, a tier code alone such as `S`, and no `sort` key at all is a scorer's deliberate choice and costs no note; a present but unusable `sort` still does). Ignored when `display = "-"` |
| `[models.attributes]` | table | no | facts about the model, below |
| `[models.assessment]` | table | no | the scorer's verdict, below |
| `[models.details]` | table | no | opaque to wt: the scorer's own working, kept for people |

`[models.attributes]`:

| key | type | rule |
|---|---|---|
| `open_weights` | boolean | absent reads as false |
| `tool_call` | boolean | absent or not a boolean means unknown, which differs from false |
| `context_ceiling` | integer | the largest window the scorer saw for the model, from 1 up to 2147483647. A hint, never a served window; absent or out of range reads as none |

`[models.assessment]`:

| key | type | rule |
|---|---|---|
| `rated` | boolean | default true for a scored entry; always false for `display = "-"`. `false` on a scored entry means the scorer shows a number but does not call it a rating (modeltiers does this for its `unrated` tier) |
| `label` | string | at most 24 printable characters (`standard`). Over the cap drops the entry |
| `summary` | string | at most 120 printable characters, one line. Over the cap drops the entry |
| `confidence` | string | `high`, `medium`, `low` or `none`; any other value reads as absent |
| `measured_at` | RFC 3339 time | when the score was measured, with an offset (or `Z`) as for `generated_at`, shown in UTC; anything else reads as absent |

`[models.details]` is read by nobody in wt. Put whatever helps a person see how
a score came about (modeltiers writes the registry rows it reached, the source
votes and the fitted values).

## The join

A scores file is joined to the registry through the identity catalog
([`wt-model identity`](wt-model.md#wt-model-identity)), never through a
provider's own model name:

- **Only `identity_name` joins.** One entry serves every registry row the
  catalog maps to that identity. A row the catalog does not list has no score.
- **`supersedes`.** An entry written under a name the catalog says a current
  identity supersedes is read under the current name.
- **First duplicate wins.** If two entries name one identity (also after
  `supersedes`), the first in file order is used and one note names the repeat.
- **Family mismatch is a warning.** An entry whose `identity_family` differs
  from the catalog's keeps its score and costs one note.
- **`catalog_version` mismatch is a `Problem` that keeps the scores.** wt reads
  the file and joins it, and reports that the scorer's catalog was another
  version. A fatal problem is never replaced by this one.
- **Unknown identities are counted, not dropped.** Entries the catalog lacks
  (`-` entries included) stay in the index and cost one note giving how many
  (`3 identities in the file are not in the catalog (they are never joined)`).

A model with no entry shows no score. Nothing in wt rates a model itself.

## When the file gives no scores

The reader never fails: a file that gives no scores is a result that is not
usable, with one line saying why. The lines are fixed text and none names the
file's path: the line travels to session machines, and a path is host-side
information. The host-side `wt-model model list` prints the line on stderr as
`wt-model: note: scores: <problem> (read <path>)`, followed by one
`wt-model: note: scores: ...` line per note ([wt-model.md](wt-model.md)); a clean file prints nothing. A session sees only
the path-free line, as the `problem` of the wire's `scores` status.

| situation | the one line |
|---|---|
| no file at the path (or no path) | `no scores file` |
| the file cannot be opened or read | `scores file cannot be read` |
| the path is not a regular file | `scores file is not a regular file` |
| the file is over 16 MiB | `scores file is over 16 MiB` |
| not valid TOML (invalid UTF-8, a nesting depth or a dotted key over the limits above too) | `scores file is not valid TOML` |
| `schema` absent or not an integer | `scores file has no integer schema (wt reads schema 1)` |
| `schema` is another number, here `N` | `scores file schema N is not supported (wt reads schema 1)` |
| no entry survived its rules | `scores file has no usable entries` |
| `catalog_version` differs (the scores are kept), here `A` against the catalog's `B` | `scores file was written against identity catalog "A", this one is "B"` |

An entry is dropped, with a note naming its position in the file, when:

- it is not a table;
- `identity_name` is empty, missing or not printable text, or over 80 characters;
- `identity_family` is not printable or over 80 characters;
- `display` is empty, over 12 characters, not printable or has a leading or
  trailing space;
- `label` or `summary` is over its cap or not printable;
- it is past the first 5000 entries (one note counts all of those).

A repeated identity is dropped too (also after `supersedes`): the first entry
is kept and one note names the repeat.

An entry is kept with a note, never dropped, for an absent or unusable `sort`
(it sorts last; a tier code alone with no `sort` key is kept without a note) and a family that differs from the catalog's. Notes are one
line each, start with `scores: `, and are capped at 20 with a final line
counting the rest. A result with no notes has an empty list, never none.

## How the file is cached

wt-model reads the file through a cache of one file: the key is the path, the
modification time in nanoseconds and the size. Edit the file and the next read
sees it. A rewrite that keeps both the size and the modification time (an
in-place rewrite of identical length within one filesystem timestamp tick) is
not seen until either changes; a scorer that writes a new file and renames it
over the old one normally changes the time (it does not on a filesystem whose
clock ticks slower than two writes). The cache holds what the file says,
not a join, so a change of the identity catalog takes effect with the file
untouched.

## Writing a scorer

1. Write `schema = 1`, a `scorer` label and `generated_at` in RFC 3339 with an
   offset or `Z` (a naive local datetime is not a time to wt).
2. Write `catalog_version` as the `version` of the identity catalog you joined
   against (`wt-model identity list --json` gives it as `catalog_version`; the
   shipped catalog is mirrored at
   [`docs/contracts/identity-catalog.toml`](../../docs/contracts/identity-catalog.toml)).
3. One `[[models]]` per identity, keyed by the catalog's `identity_name`. Add
   an entry with `display = "-"` for a model you know and chose not to score;
   leave out one you know nothing about.
4. Keep `display` to 12 characters, `label` to 24 and `summary` to 120.
5. Write `sort` as a finite number for every scored entry. If you have none,
   leave the key out; do not write `nan`. A tier code alone as `display` (`S`) with no `sort` key is
   read as deliberate and costs no note; a number in `display` promises a `sort`.
6. Put private working under `[models.details]` or in tables of your own.
7. Write the file to a temporary name and rename it over the target, so a
   reader never sees half a file and the size or time normally changes.
8. Check the result against this page and the fixture. `wt-model serve` reads
   the file on every request and `wt-model model list` reads it on every run;
   the second says on stderr why a file gives no scores, or names the entries
   it dropped, and the picker's TIER column shows the `display` of each row
   the file scores.

## Example

An abridged example: the head and first entry of the contract fixture (its
other entries, the `[inventory]` and `[alignment]` tables and the rest of the
sources are left out). `[models.details]`, the private tables and every source
key beyond `status` are opaque to wt.

```toml
schema = 1
scorer = "modeltiers"
generated_at = "2026-10-12T15:58:00Z"
catalog_version = "fixture-1"
contracts_version = "fixture-1"

[sources.epoch]
status = "ok"
fetched_at = "2026-10-12T15:58:00Z"
records = 6

[[models]]
identity_name = "glm-5.3"
identity_family = "glm-5.3"
display = "S44"
sort = 44.3

[models.attributes]
open_weights = true
tool_call = true
context_ceiling = 1048576

[models.assessment]
rated = true
label = "standard"
summary = "score 44 (3 sources) · high confidence"
confidence = "high"

[models.details]
models_dev_key = "zhipuai/glm-5.3"
rows = [
    "ollama/glm-5.3:cloud",
    "openrouter/z-ai/glm-5.3",
]
chosen_row = "ollama/glm-5.3:cloud"
```

The whole file: [`docs/contracts/scores.sample.toml`](../../docs/contracts/scores.sample.toml).
