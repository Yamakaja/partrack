# `pt` — the partrack command-line client

`pt` drives your partrack instance from a terminal: parametric part search,
stock levels and locations, distributor listings, notes and datasheets, and the
whole workflow around them — create a project, import its BOM, resolve the
lines, plan and submit a build, convert the cart into orders, receive them,
assemble, and check parts out — plus correcting the catalog itself, finding
everywhere a part is used, and keeping lists of parts. It is built for non-interactive use — every
input is a flag or an argument and nothing ever prompts, plain column-aligned
text by default, `--format json` for anything that gets parsed, data on stdout
and diagnostics on stderr.

It is a sibling to [`dks`](https://github.com/…/dks) (DigiKey catalog research):
same conventions, same output discipline, pointed at your own library instead of
a distributor's.

```sh
go build -o pt ./cmd/pt
# or
go install github.com/Yamakaja/partrack/cmd/pt@latest
```

## Authentication

```sh
pt --url https://partrack.example.com auth login   # prompts for email + password
pt auth status
pt auth logout                                     # revokes the token, then removes it
```

`auth login` signs in, mints an API token named `pt@<hostname>`, closes the
session it used, and stores the token with `0600` permissions. Your password is
never written to disk.

If you sign in through **OIDC or LDAP** and have no local password, create a
token in the web UI and hand it over instead:

```sh
pt auth login --token ptk_…
```

For CI, set `PARTRACK_TOKEN` and skip login entirely.

## Configuration

Precedence: built-in defaults < config file < environment < flags.

| What | Flag | Env | Default |
|---|---|---|---|
| Server URL | `--url` | `PARTRACK_URL` | — (required) |
| Active team | `--team` | `PARTRACK_TEAM` | the only team you belong to |
| API token | — | `PARTRACK_TOKEN` | stored by `auth login` |
| Output format | `--format` | — | `plain` |
| Config dir | `--config-dir` | `PT_CONFIG_DIR` | `$XDG_CONFIG_HOME/partrack` |
| Cache dir | `--cache-dir` | `PT_CACHE_DIR` | `$XDG_CACHE_HOME/partrack` |

`-v` / `--debug` logs each HTTP request and its status to stderr, which is the
quickest way to see the query a command actually sent.

The config and cache directories fall back to `~/.config/partrack` and
`~/.cache/partrack` when `XDG_*` is unset. State found in the old
`os.UserConfigDir` location is migrated on first run, with a note on stderr.

```sh
pt config show          # resolved settings, with where the token came from
pt config get team
pt config set team Lab
pt config path
pt config clear-cache
```

Settings live in `config.json`; the token lives in a separate `credentials.json`
at mode `0600`, so the config file never holds a secret and is safe to share.

## Addressing an object

Every command that takes a part accepts, tried in this order:

| Form | Meaning |
|---|---|
| `@3` | row 3 of your last listing |
| `3f2a1111-…` | a full part id |
| `3f2a` | an id prefix, matched against parts you have recently seen |
| `RC0402FR-0710KL` | an exact MPN |
| `stm32f103` | a substring of MPN, description, manufacturer or alias |

A reference that matches several parts prints the candidates and exits **5**
rather than picking one, so a script never acts on a part you did not name. A
substring match that resolves to exactly one part reports which one it chose, on
stderr.

```sh
pt parts 10k 0402
pt show @2
pt stock RC0402FR-0710KL
```

Projects, orders, builds and checkouts use the same ladder, with the text form
matched against whatever identifies that kind:

| Kind | Text form matches |
|---|---|
| project | the project name |
| order | the external reference, then the distributor name |
| build | the project name or the BOM revision label |
| checkout | nothing — a checkout has no name, so use `@N` or an id prefix |
| storage location | the label, exactly, then as a substring |
| BOM line | a designator (`R12`), or a line id prefix |
| cart item | the part in the cart, by any part form above |
| order line | the SKU, then the part's MPN, or a line id prefix |
| list | the list name — yours and the team's shared ones, archived included |
| list row | the part on the list, by any part form above |

A BOM line is looked up in a revision: the one named by `-P/--project` and
`--revision`, else the revision the last BOM command (`bom show`, `bom stock`,
`bom import`) worked on, else the project's active one.

**`@N` is scoped to the kind of the last listing.** After `pt orders list`, `@1`
is an order; asking `pt show @1` for a part then fails with a usage error naming
the command that would refresh the set, rather than fetching a part by an
order's id.

```sh
pt orders list
pt orders show @1          # the first order
pt show @1                 # exits 2: the last listing was orders
```

`pt cart show`, `pt bom show` and `pt lists show` are the exceptions that prove
the rule: their rows *are* parts, so they leave `@N` addressing parts — `pt show
@2` on a cart row is the useful next step. The same `@N` also names the **row**
to the commands that take one: after `pt bom show`, `pt bom resolve @3 …` acts
on line 3, after `pt cart show`, `pt cart set @2 -q 50` on cart item 2, and
after `pt lists show Bench`, `pt lists check Bench @2` on row 2. (Name the list
itself by name there: `@1` now means a row, not a list.)

`pt find` and `pt used-by` number their rows across every kind they found, and
each `@N` keeps its own kind: `pt show @1` on a part row, `pt orders show @5` on
an order row. A command asked for the wrong kind exits 2, as above.

## Commands

**The parts library**

| Command | Purpose |
|---|---|
| `pt parts [text…]` | search the catalog — value-aware (`pt parts 10k 0402`); alias `pt search` |
| `pt filters <category>` | the parameters carried by parts in a category, with the values in your catalog |
| `pt categories [query]` | browse the category tree with your part counts |
| `pt show <part>` | full dossier: identity, inventory, parameters, listings, note, reservations |
| `pt stock <part>` | on-hand vs reserved vs free, thresholds, location, ledger |
| `pt where [part]` | locate a part, list a location's contents, or print the storage tree |
| `pt find <text>` | one search across parts, projects, revisions, orders, builds and locations |
| `pt used-by <part>` | everywhere the team uses a part: BOMs, orders, builds, checkouts, the cart, lists |
| `pt part history <part>` | who edited a part, when, from which team, and what changed |
| `pt lists` / `lists show <list>` | your lists of parts and the team's shared ones; a list's rows and ticks |

**The workflow: BOM → shortfall → cart → order → build**

| Command | Purpose |
|---|---|
| `pt projects list` / `show <project>` | projects, their active revision and its resolution summary |
| `pt bom check <file>` | how partrack will read a BOM file, before importing it (local, no server) |
| `pt bom show <project>` | an imported revision's lines and how each one resolved |
| `pt bom stock <project> --quantity N` | what building N boards would take, line by line |
| `pt cart show` | the team's cart, with the listing each item will be ordered from |
| `pt orders list` / `show <order>` | purchase orders and their line items |
| `pt builds list` / `pipeline` / `show <build>` | assembly runs and the stock they reserve |
| `pt checkouts list` / `show <checkout>` | ad-hoc withdrawals and the ledger entries they made |

**Changing things** (see [Writing](#writing) for the rules)

| Command | Purpose |
|---|---|
| `pt projects new` / `set` / `archive` | create a project; rename it, change its description, source URL or status |
| `pt bom import <project> <file>` | import a BOM file as a new revision and wait for it to resolve |
| `pt bom activate <project> <rev>` | make a revision the active one |
| `pt bom resolve <line> <part>` / `--create-generic` | choose the part a line resolves to |
| `pt bom candidates <line>` | catalog parts that satisfy a line's parametric spec |
| `pt bom ignore` / `unignore <line>` | leave a line out of stock checks, builds and the cart |
| `pt bom accept --fuzzy` | accept every fuzzy MPN match in a revision |
| `pt bom import-part <line> --listing dist:SKU` | import a part from a distributor and resolve the line to it |
| `pt bom subs <line>` / `add` / `rm` / `order` / `copy` | a line's approved substitutes |
| `pt builds new <project> -q N [--submit]` | plan a build; `--submit` reserves stock and fills the cart |
| `pt builds set` / `exclude` / `override` / `submit` | adjust a draft build, then submit it |
| `pt builds assemble <build> --yes` / `cancel --yes` | record the build assembled (deducts stock), or cancel it |
| `pt cart add` / `set` / `rm` / `clear` / `low-stock` / `refresh` | edit the cart |
| `pt cart convert [--distributor X] --yes` | turn the cart into draft orders, one per distributor |
| `pt orders edit` / `export` / `placed` / `receive` / `cancel` | take an order from draft to received |
| `pt stock add` / `remove <part> N` | write a stock adjustment |
| `pt stock set <part> [N] [--location --min --reorder]` | set the count after a stocktake, or the location and thresholds |
| `pt checkout <part> N [<part> N…]` | withdraw parts for use outside a build |
| `pt where mv <part>… <location>` | move parts to a storage location |
| `pt locations [tree]` / `new` / `rename` / `rm` | manage the storage tree |
| `pt part set <part>` | change a part's MPN, manufacturer, descriptions, category, package, datasheet, lifecycle |
| `pt part alias <part> [add\|rm …]` | a part's alternative part numbers |
| `pt part param <part> name=value… [--rm name]` | set or remove a part's own parameter values |
| `pt part regenerate-name <part>` | rename a generic part from its parameters |
| `pt lists new` / `rename` / `share` / `unshare` / `archive` / `unarchive` / `rm` | manage a list |
| `pt lists add` / `remove` / `check` / `uncheck` | a list's rows, and ticking them off |
| `pt lists pin` / `unpin` | pin a list to the top of *your* `pt lists` (pins are per user) |

**Everything else**

| Command | Purpose |
|---|---|
| `pt teams` | the teams you belong to |
| `pt auth` / `pt config` | credentials and settings |

Most list commands share `--fields`, `--limit`, `--offset` and `--format json`;
`pt <noun> list --help` names the columns that noun offers.

Two flags take an **optional** value and so require it attached:
`--history=20` (`pt stock`) and `--params=tolerance,power` (`pt parts`).
Bare `--history` / `--params` use their defaults; detached, the value is left
behind as a stray argument and the command exits 2 saying so.

Reading anything, the cart included, needs only the **viewer** role — except
lists, which are personal working sets and need **member** even to read. Writes
need **member**, except cart and order writes (`pt cart add…convert`, `pt orders
edit…cancel`, receiving included), which need **purchaser**. A role you do not
hold comes back as exit **3**.

### Searching

`pt parts [text…]` searches the **whole catalog**; `--in-stock` (the same as
`--stock in`) keeps only what you hold. `pt search` is an alias.

Free text is **value-aware**. Each word is read before it is searched for: a
word with a unit becomes a parameter filter, the unit implies the category, and
a chip size or package family becomes the package.

```sh
pt parts 10k 0402 1%              # resistance=10k tolerance=1% package 0402, in Resistors
pt parts 100n 50V X7R 0603        # capacitance, voltage_rating, dielectric — Capacitors
pt parts 10uH 2A                  # inductance, current_rating — Inductors
pt parts STM32 --in-stock         # no value: matched as text
pt parts -c "Ferrite Beads" 600 0603   # with -c, a bare number is the category's own value
```

| Word | Read as |
|---|---|
| `10k` `4k7` `0R22` `100R` `47Ω` `10kohm` | resistance → Resistors |
| `100n` `22p` `10uF` `1nF` | capacitance → Capacitors |
| `10uH` `4.7mH` | inductance → Inductors |
| `X7R` `C0G` `NP0` … | dielectric → Capacitors |
| `1%` `25V` `2A` `1/4W` `16MHz` | tolerance, voltage_rating, current_rating, power_rating, frequency |
| `0402` `0805` … `SOT-23` `SOIC-8` | the package (also matches the canonical package) |
| anything else | text |

The reading is always echoed on stderr (and as `read_as` in JSON), so a misread
is visible rather than an empty result; `--literal` turns it off. Two words that
imply different categories (`10k 100nF`), or two values for one parameter, are a
usage error — use `--param slug=LOW..HIGH` for a range. Under `-c`, a unitless
magnitude (`600`, `1k`) reads as that category's value parameter, and a word
with a unit still names its own parameter but implies nothing.

Words left as text are matched **word by word**: each must appear somewhere in
the MPN, description, manufacturer, package or an alias, in any order.

`--param` takes the full grammar when a word is not enough:

```sh
pt parts -c Capacitors --param capacitance=100n..1u --package 0603
pt parts --stock low --fields mpn,stock,min,loc --sort stock
```

Other filters: `--mpn` (exact), `--scope global|team`, `--lifecycle`,
`--location` (includes descendant locations), `--limit` / `--offset` / `--all`.

`--all` walks every page in 200-row steps, up to **2000 rows**. Past that it
stops and says so on stderr rather than silently returning a partial answer.

### The `--param` grammar

`--param` is repeatable. Slugs come from `pt filters <category>`; values go
through the same SI grammar the BOM importer uses, so RKM (`4k7`, `0R22`), SI
prefixes, fractions (`1/8W`) and ppm all work.

| Form | Meaning |
|---|---|
| `resistance=10k` | a ±1% band around 10 000 (`--param-tolerance` to change, `0` for exact) |
| `resistance=9k..11k` | an inclusive range |
| `resistance='>=10k'` | an open lower bound (`>` is accepted; bounds are always inclusive) |
| `resistance='<=1M'` | an open upper bound |
| `mounting_type=SMD,THT` | enum / text — matches any listed value |

A bare value gets a band rather than an exact match because a stored `0.1 µF`
and `100 nF` differ in the last floating-point bit. The band is tight enough to
separate adjacent E96 values, and the search footer always prints what your value
actually became:

```
3 parts · team Lab · Resistors · resistance 9.9 kΩ..10.1 kΩ · tolerance 0.99 %..1.01 %
```

Enum matching is **exact string equality** server-side, which is why
`pt filters` prints the vocabulary actually present in your catalog — copy those
strings verbatim.

### What is filterable, and why

Parameters are curated in three admin-managed layers (see
[datamodel.md](datamodel.md) for the model). All three affect what `--param` can
do:

1. **The parameter registry** — canonical definitions (slug, unit, `value_type`).
2. **Distributor parameter mappings** — each distributor's own parameter ids are
   mapped onto registry definitions. Enrichment auto-registers newly-seen ones
   *unmapped*, awaiting admin review.
3. **The category class profile** — `value_param` (which slug a bare value
   encodes) and `primary_params`, set per category.

The consequences worth knowing:

**Unmapped parameters cannot be filtered.** Filtering keys on the canonical
`parameter_id`, so a parameter still awaiting admin mapping is stored and
displayed but unmatchable. `pt show` prints each parameter's slug and marks these
`(unmapped)`, so their absence from `pt filters` is explained rather than
mysterious.

**Class profiles live on the class, not the leaf.** `Resistors` carries
`value_param: resistance`; its child `Chip Resistor - Surface Mount` — where the
parts actually sit — carries nothing, and the server's schema endpoint reads only
the category you ask for. `pt` walks the cached tree and reports the inherited
profile, naming where it came from:

```
Category      Resistors / Chip Resistor - Surface Mount
Value param   resistance
Profile from  Resistors

SLUG            NAME           UNIT  TYPE     IN YOUR CATALOG
power_rating +  Power Rating   W     numeric  63 mW .. 400 mW
resistance *    Resistance     Ω     numeric  1 Ω .. 1.47 MΩ
tolerance +     Tolerance      %     numeric  0.1 % .. 1 %
```

`*` marks the value parameter, `+` the curated primary set. The values column is
catalog-derived — what your parts actually hold — because that is what a filter
can match.

**Range parameters are a trap.** A `range` parameter (`temperature_range`,
`voltage_supply_range`, …) stores the span's lower bound in `numeric_value` and
the upper in `numeric_value_max`, and the server's filter compares **only the
lower bound**. So `--param temperature_range=85` finds parts whose *minimum*
rating is 85 °C, not parts rated up to 85 °C. `pt` warns on stderr whenever you
filter one. They are also omitted from `pt filters` entirely (the catalog
endpoint excludes them), so the command names them explicitly instead.

### Narrowing a dossier

`pt show <part>` prints six sections; `--only` picks among them:

```sh
pt show @1 --only params,listings
pt show @1 --only stock            # alias for `inventory`
```

Sections: `identity, inventory, params, listings, note, allocations`.
`specs` / `parameters` and `stock` are accepted as aliases for `params` and
`inventory`.

Two other narrowing flags are easy to miss: `pt categories --non-empty` hides
categories your team holds nothing in (and `cats` is an alias for the command),
`pt filters <category> --max-values N` caps how many observed values each
parameter lists, and `pt where --location X --limit N` bounds a location listing.

### Checking a BOM before importing

BOM import is where most friction lives, and most of it is decided before the
server is involved — in how the file parses and which column means what.
`pt bom check` runs that stage locally and prints what partrack will make of it:

```sh
pt bom check board.csv
pt bom check board.csv --problems              # only the rows needing attention
pt bom check board.csv --map "Comment=value"   # Altium calls the value column Comment
pt bom check board.csv --delimiter ';' --skip 3 --comment '#'
```

It needs no server, no team and no login, and it imports nothing. What it shows:

- **The column mapping** it inferred, so a `Comment` column silently ignored is
  visible before it costs you a review cycle. Override with `--map`, by header
  name or by 1-based position.
- **Every row the import would drop.** The wizard discards any row with no
  reference designators or a non-positive quantity, silently — a blank quantity
  cell removes the line from your BOM with nothing said. Each one is reported
  with its line number and the reason.
- **Quantities the importer coerces.** The wizard parses quantity with
  JavaScript's `parseInt`, so `1,000` imports as **1**. `pt` reproduces that
  (predicting the import, not improving on it) and flags it.
- **How each line is interpreted** — route, category, package and the parameters
  extracted from the value, next to the raw cells they came from. This is the
  cross-check: what you wrote beside what partrack understood.

Rows are ordered attention-first, the way the review gate orders them. `!` marks
a row the gate will surface; `~` marks one whose value did not parse cleanly, and
those carry their unattributed tokens as `residue:…`, which is usually the clue
to what was misread.

Two structural warnings are worth acting on before you import:

- **SKUs with no distributor.** The import resolves a SKU only against a known
  distributor, so a BOM with a SKU column and no distributor column resolves
  none of them — they fall through to the MPN and parametric tiers.
  `--distributor <name>` models choosing one.
- **Designator count vs quantity.** `R1,R2` with quantity 5 is a BOM error the
  importer will faithfully carry through.

#### Forecasting what will resolve

Everything above is the parse. `--resolve` adds the other half: what each line
would actually resolve to, against your catalog.

```sh
pt bom check board.csv --resolve
pt bom check board.csv --resolve --project "Rev C Mainboard"
```

This part needs a login and a team. The forecast is not computed locally — the
server walks the **real** resolution tier ladder (`internal/bomresolve`, the same
code the import job runs) and reports the outcome per line. It writes nothing:
no revision, no line items, no distributor lookups, no inventory entries.

```
OUTCOME         LINES  MEANING
auto_mpn        3      resolves — exact MPN in your catalog
auto_generic    3      resolves — one catalog part satisfies the parametric spec
auto_mpn_fuzzy  2      resolves, but flagged — MPN matched as a substring
ambiguous       3      needs you to pick — several parts match
importing       3      not in your library — will be looked up at the distributor
unresolved      2      unresolved — nothing matched and there is nothing to look up

8 of 16 lines resolve without you.
```

Lines that need attention are then listed individually, with the candidates an
ambiguous line was choosing between (and their stock, so a pick can be made on
what you actually have).

**Pass `--project` when you have one.** The prior-revision tier and the project's
remembered interpretations are both project-scoped, so without it a re-imported
BOM reports lines as unresolved that the real import would carry forward.

Two limits are inherent rather than fixable: a line marked `importing` depends on
a distributor API call the preview does not make, and the forecast is against the
catalog as it stands — parts created during an import can change what later lines
match. See [bom-import.md](bom-import.md) for the full flow.

### Reading an imported BOM

`pt bom show <project>` prints the line items of a revision — the designators,
what each line resolved to, and the state that decided it. Without `--revision`
it reads the project's **active** revision, which is the one stock checks and
builds run against.

`--unresolved` narrows to the lines that still need a person. That includes
`auto_mpn_fuzzy`, which does resolve: a substring MPN match is a weaker claim
than an exact one, so the review queue surfaces it and so does this.

```sh
pt bom show "Power Supply v2"
pt bom show @1 --unresolved
pt bom show @1 --revision rev-2 --fields refdes,qty,value,mpn,state
```

Columns: `id, refdes, qty, value, footprint, bom_mpn, mpn, mfr, pkg, stock,
state, subs, desc`. `bom_mpn` is what the file said; `mpn` is what it resolved
to, and comparing the two is usually the point.

### Checking stock for a build

```sh
pt bom stock "Power Supply v2" --quantity 10
pt bom stock @1 --quantity 25 --short
```

`--quantity` is required. Build quantity is **ephemeral** — a parameter of the
question, not a property of the project — so there is no default to fall back
on. `--short` keeps only the lines with a shortfall, which is the question you
were actually asking.

The header reports `fully buildable`: how many complete boards current stock
covers, which is a different number from "is line N short". Per line you get
need, on hand, reserved (by other builds), free, on order and short. A line
fitted with an approved substitute names the substitute, not the primary part.

### Orders, builds, the cart

```sh
pt orders list --status open           # every status that is not yet terminal
pt orders show @1
pt builds list --project "Power Supply v2" --status pending
pt builds pipeline                     # active builds, grouped into their four stages
pt builds show @1 --preview            # what it will consume, line by line
pt cart show --demands                 # …and which pending builds asked for it
pt checkouts list
```

`--status open` on `pt orders list` is not a server-side value: it expands to
`draft,exported,submitted,placed,partially_received`, one request each, merged and
re-sorted newest-first.

`pt cart show` marks each listing `auto` or `by hand`. An `auto` listing was
picked by the team's sourcing policy, and `--fields …,reason` says which rule
applied — plus `(stale stock)` when a preference was honoured against stock data
old enough that the server flagged it. An item with **no** listing cannot be
ordered at all, and is called out under the table rather than silently costing
nothing.

`pt builds show --preview` is opt-in because the endpoint behind it costs the
server a query per BOM line.

`GET …/orders/{id}/export` transitions the order to `exported`, so it is a
write: `pt orders export --yes`. `GET …/orders/{id}/distributor-status` calls the
distributor and caches the result onto the order, so it sits behind an explicit
`pt orders show --distributor-status`.

### Columns

`--fields` picks and orders columns for both plain and JSON output. Every list
command has one; `pt <noun> list --help` names its columns, and an unknown field
exits 2 listing the ones that exist.

For `pt parts` the default is `mpn,mfr,desc,pkg,stock,loc,status`, and the
available set is `id, uuid, mpn, mfr, desc, category, pkg, status, scope, stock,
min, reorder, loc, tracked`.

`--wide` (`pt parts`) stops the description column being truncated.

`--params` adds parameter columns — bare for every parameter in the result set,
or `--params=tolerance,power` for a subset. It **requires `--category`**, because
the server only returns parameter values when a category filter is present.

`--sort <field>[:desc]` sorts the rows you fetched. The parts endpoint always
orders by MPN, so any other order happens client-side; when the result set is
larger than what was fetched, `pt` says so rather than implying a global sort.

An empty `stock` column means the part has **no inventory entry** — a different
statement from holding zero, and the two never render alike. In JSON that is
`null` versus `0`.

### JSON output

Values are JSON-native: quantities are numbers, `tracked` is a boolean, and
anything absent is `null` — never the `—` placeholder used for display.

```sh
pt --format json parts --fields mpn,stock,loc | jq '.items[] | select(.stock == null) | .mpn'
pt --format json show @1 | jq '.part.listings[] | {distributor_name, stock_available, unit_price}'
pt --format json stock @1 | jq '.quantity_free'
pt --format json bom stock @1 --quantity 10 | jq '.items[] | select(.shortfall > 0) | .resolved_part_mpn'
pt --format json cart show | jq '[.items[].line] | add'
pt --format json orders list --status open | jq '.items[] | {ref, status, total}'
pt --format json builds show @1 | jq '.build.allocations[] | {part_mpn, quantity_reserved}'
```

## Writing

Every write follows the same rules:

- **Flags, never prompts.** Every input is an argument or a flag, so a script
  or an agent can drive `pt` unattended.
- **`--yes` guards what cannot be taken back.** Cancelling (builds, orders),
  clearing or removing (cart items, substitutes, locations, a part's aliases and
  parameter values, list rows, a whole list), converting the cart, assembling a
  build, exporting an order, and sweeping every tick on a *shared* list
  (`--all`, `--none`, `--invert` — it rewrites teammates' ticks too; on your own
  private list a sweep needs no `--yes`) refuse without `--yes`. They print what they *would*
  have done and exit **7**, having sent nothing. Setting a field — even to empty
  — is not a removal: every part edit is in `pt part history`.
- **`--dry-run` previews** where there is something to preview: `pt bom import`
  shows the revision it would post, `pt bom accept --fuzzy` lists the lines it
  would accept.
- **Writes print the result.** Each write prints the object it changed, as the
  matching `show` would: the build after `builds submit`, the order after
  `orders receive`, the stock figures after `stock add`. With `--format json`
  that is the object itself. Notes on what happened go to stderr.
- **A conflict exits 1.** The server's 409s — a stale state, an order not
  receivable, nothing to convert — exit **1** with the server's message, not a
  usage code.

### The lifecycle

```sh
pt projects new "Power Supply v3" --desc "48V → 5V/3A"
pt bom import @1 board.csv                     # becomes the active revision
pt bom show @1 --unresolved
pt bom resolve C7 GRM155R71C104KA88D           # by designator, in that revision
pt bom resolve R12 --create-generic            # the value + footprint as a generic part
pt bom import-part U3 --listing DigiKey:296-1395-5-ND
pt bom accept --fuzzy --dry-run
pt bom stock @1 -q 10 --short

pt builds new "Power Supply v3" -q 10 --submit # reserves stock, shortfall into the cart
pt cart show
pt cart convert --distributor DigiKey --yes    # one distributor's draft order; @1 is it
pt orders export @1 --yes -o digikey.csv
pt orders placed @1 --ref 81234567
pt orders receive 81234567                     # everything outstanding, in one call
pt builds assemble "Power Supply v3" --yes     # deducts the build's parts

pt checkout LM358DR 2 --reason "repair #41"
pt stock set LM358DR 37 --reason stocktake
pt where mv LM358DR LM2904DR "Drawer B"
```

### Importing a BOM

`pt bom import <project> <file>` parses the file exactly as `pt bom check` does,
then posts it as a new revision. Column roles are decided in three layers: the
header names are auto-mapped, then the mapping the project remembers from its
last import (from the web wizard or from `pt`) is applied by exact header name,
then `--map <header|number>=<role>` overrides both. The mapping used is written
back to the project in the web wizard's shape, so the next import — from either
side — starts from it.

Warnings never block. A file with no designator or no quantity column imports
nothing, so it refuses unless `--force`. The label defaults to the next `rev-N`;
the revision becomes active unless `--no-activate`. The command waits, with a
progress line on a terminal, until every line has resolved or been handed to a
distributor lookup (`--timeout`, default 2m; `--no-wait` returns at once), then
prints the revision as `pt bom show` would. A timeout is a note, not an error:
the import carries on server-side.

### Builds and the cart

`pt builds new -q N --submit` creates and submits in one step. Submitting can
briefly race the server computing substitute selections; `pt` waits that out
(`--timeout`), and refreshes stale selections once before giving up.

`pt cart convert` converts everything by default. `--distributor X` converts
only items sourced from X. A build whose shortfall is still partly in the cart
stays **pending**, and its draft orders already count as supply. It becomes
**ordered** when the last of its shortfall is converted. The new orders become
the `@N` set, so `pt orders placed @1` follows naturally.

### Orders

`pt orders receive <order>` books everything outstanding in one transaction;
`--line <line>=<qty>` (repeatable) receives part of a delivery. Received parts
go to the builds waiting on them first, and a build whose parts have all arrived
becomes **ready**. Parts with no inventory entry get one.

### Stock

`pt stock add|remove <part> N` writes a ledger adjustment. `pt stock set <part> N`
writes whatever adjustment brings the count to N. `pt stock set` also takes
`--location` (`none` clears), `--min` and `--reorder` (`none` clears either). A
part with no inventory entry gets one first. `pt checkout` records a withdrawal
as a checkout rather than a bare adjustment. It fails, changing nothing, if any
part is short. A warning on stderr flags dipping into stock reserved for a build.

### Editing parts

```sh
pt part set @1 --desc "10k 1% 0402 thick film" --package 0402
pt part set LM358DR --mpn LM358DRG4 --keep-old-mpn
pt part set @1 --short ''                       # '' clears a field
pt part alias LM358DR add LM358-DR
pt part alias LM358DR rm LM358-DR --yes
pt part param @1 resistance=4k7 tolerance=1%
pt part param @1 --rm tolerance --yes
pt part history @1
pt part regenerate-name @1                      # a generic part, after its params changed
```

Every part write names the acting team (`?team_id=`): a **global** part is
shared by every team, any member may correct it, and the edit is recorded
against them and their team. `pt part history` reads that record across all
teams, newest first, with each field's old and new value. Fields you set are
**pinned** — `pt show` lists them under *Edited by hand* — so a later
distributor enrichment does not overwrite them; lifecycle is the exception and
follows the distributor again.

A part keeps an MPN or a description; an edit that would leave neither is
refused. Renaming onto an MPN and manufacturer another part already has is
refused too (exit 1, nothing changed) and the other part is printed and becomes
`@1`, so `pt show @1` looks at it. `--keep-old-mpn` keeps the replaced MPN as an
alias, which BOM import and the scanner fall back to.

`pt part alias` lists aliases with their source. Only the ones added by hand can
be removed; distributor aliases are replaced on each enrichment.

`pt part param` names a parameter by its slug (`pt filters`), its display name,
or the name it already has on the part. Overriding a distributor value reuses
that parameter's name, so the override takes its registry mapping; a name the
registry does not know is stored as **free text** (said on stderr) — shown, but
never matched by a filter. Values go through the same SI grammar as `--param`,
and one that does not read as a number is flagged. With no `name=value`, the
command lists the part's parameters. Removing a value reverts to the
distributor's, where there is one.

### Where a part is used

```sh
pt used-by LM358DR
pt used-by @1 --section projects,builds
pt used-by @1 --all-revisions
```

Sections: the BOMs naming the part (as the part, or as an approved substitute
for another), the orders that bought it, the builds that reserve or consumed
it, the checkouts that withdrew it, the cart, and the lists it is on. BOM rows
come from each project's **current** revision; rows on superseded revisions are
counted in a footer and shown with `--all-revisions`. Rows are numbered across
sections and `@N` keeps each row's kind — a BOM row is its project. Cart rows
are not numbered (`pt cart show` numbers the cart). `--format json` returns the
server's whole usage payload.

### Lists

```sh
pt lists                                         # mine, then the team's shared ones
pt lists new "Bench restock" --shared
pt lists add "Bench restock" LM358DR 10 --note "drawer B"
pt lists add "Bench restock" --from-search 10k 0402 --in-stock
pt lists show "Bench restock"
pt lists check "Bench restock" @2 @3             # rows of the listing just shown
pt lists check "Bench restock" --none --yes      # clear every tick (shared list)
pt lists pin "Bench restock"                     # leads your `pt lists` from now on
pt lists remove "Bench restock" LM358DR --yes
pt lists archive "Bench restock"
pt lists rm "Old list" --yes
```

A list is private to its owner until shared. On a shared list any member may
add, remove and tick rows; renaming, sharing, archiving and deleting stay with
the owner, and `pt` says whose list it is (exit 3) rather than trying. An
archived list is always private: archiving a shared list unshares it, and it
must be unarchived before it can be shared again. `pt lists` hides archived
lists unless `--archived`.

Adding a part already on a list adds to its quantity. `--from-search` takes the
words and filters of `pt parts` — read the same way, echoed on stderr — and adds
every match, across all pages, as rows without a quantity (the server refuses
above 2000). Ticks are stored, with who made them, so a teammate or the phone's
Pick mode sees them; a row ticked again keeps its original tick.

## Caching

`pt` caches **only reference data** — the category tree and the parameter
registry — for 30 days, plus the last result set for `@N` addressing. Stock,
price, and location are **never** cached: your server is on your network with no
API quota, and a cached stock figure would defeat the point of asking. Use
`--refresh` to re-fetch reference data, or `pt config clear-cache` to drop it.

This is the deliberate opposite of `dks`, which caches aggressively because
DigiKey rations requests.

## Driving `pt` from an agent

`skills/partrack/SKILL.md` is a Claude skill covering the command surface, the
conventions above, and the three data-model facts that otherwise produce
confident wrong answers (unmapped parameters, inherited class profiles, and
range parameters comparing only the lower bound). Symlink it into
`~/.claude/skills/partrack` to install it.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | success |
| 1 | error |
| 2 | usage — bad flag, bad `--param`, unknown command |
| 3 | authentication — no token, expired token, forbidden |
| 4 | not found — no such part, category, location, or `@N` out of range |
| 5 | ambiguous — the reference matched several objects; candidates are listed |
| 6 | network — the server could not be reached |
| 7 | confirmation needed — a destructive write was run without `--yes`; nothing was sent |

A 409 from the server (a state conflict) exits **1**.

## Known limits

- **A list row's quantity and note cannot be rewritten from `pt`.** `pt lists
  add` sets them when adding (adding again sums the quantity); replacing either
  afterwards, and the list's quantity-capture toggle, are web/phone only.
- **Distributor stock and price are not in the search response.** Your own
  inventory rides along free with `GET /parts`; distributor availability costs
  one call per part, so it appears in `pt show`, not in `pt parts`.
- **Distributor configs, the dashboard and the activity log have no commands.**
  They are surfaces `pt` simply has not reached yet.
- **`pt orders list --status` costs one request per status.** The endpoint takes
  a single status, so `--status open` — five statuses — is five requests, and its
  reported total is their sum rather than a de-duplicated count.
- **BOM revision listings are not paginated server-side.** `pt bom show` fetches
  every line and filters locally; `--limit` clamps what is *printed*, not what is
  fetched.
