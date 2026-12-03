# Lists

A **list** is your scratchpad of parts. Where the [cart](cart.md) answers "what does the team need to buy" and a [build](builds.md) answers "what does this board consume", a list has **no meaning of its own** — it's just a bag of parts you're working with right now: the pile on your bench, leftovers from a cancelled prototype, things you want to check out in one go.

Lists are **private until you share them**: a new list is visible only to you. They live within a team (their parts come from that team's catalog), and you can [share a list with the team](#sharing-a-list-with-the-team) when a pile is a team job. Any team role of **member** or above can use lists.

---

## The list panel

Lists live in a **floating panel** in the bottom-right corner — not a regular page. Collapsed, it's a small pill showing the active list's name and part count. Click the pill to expand it; collapse it again with the chevron. The panel **stays with you as you navigate** — carry your list from the parts catalog to the cart to a build without losing it.

- **Create a list** from the panel header's dropdown (**+ New list**). New lists are named automatically ("Untitled list — Jul 17"); click the pencil to rename.
- **Switch lists** from the same dropdown — one list is active at a time. Type in its search box to find a list by name (or by its owner's name); Enter opens the first match. Lists teammates have shared appear under **Shared with team**, with the owner's name. See [Finding your lists](#finding-your-lists) for how the dropdown is ordered.
- **Add parts** with the search box at the bottom of the panel. It searches your team's part catalog; pick a part, and focus jumps to the quantity field — type a count, or just press Enter to add the part without one. Parts not in the catalog yet must be [resolved and imported](scanning.md) first.
- **Quantities are optional.** A list is a *set of parts* first; each row can carry a count. Rows without one show a **—** and are skipped (and reported) by any operation that needs quantities. Click a quantity to edit it; clear it to remove it.
- **Notes**: hover a row for **Add note** — a free-text annotation ("half reel", "from cancelled proto").
- Adding a part that's already on the list **merges**: an add with a quantity sums onto the row; an add without one leaves the stored quantity alone.
- Hover any part number for the usual part card — description, parameters, **stock on hand and storage location**, so the list doubles as a "where do these live?" view.

## Finding your lists

Lists are ordered **for you**, the same way in the panel's dropdown, on the Manage lists page and on the phone:

1. **Pinned** lists first. Click the ☆ next to any list — yours or one shared with the team — to pin it (or use **Pin list** in the panel's **⋯** menu). Pinned lists get their own **Pinned** group at the top of the dropdown. Click the ★ again to unpin.
2. Then the lists **you** used most recently — switched to, opened from a link or on the phone, created, or worked on (adding parts, ticking rows, scanning).
3. Then everything else, most recently changed first.

Pins and "recently used" are personal: your teammates never see your pins, and their use of a shared list doesn't reorder yours.

Lists teammates shared that **you have never opened** fold away under **Other shared lists (N)** — click it to expand. They show up normally once you open one (and while you're searching). Your own lists never fold.

If a pinned list stops being shared with you (or is deleted), it simply disappears from your lists.

## Sharing a link to a list

Every list has its own link. Choose **Copy link** in the panel's **⋯** menu (or the **Copy link** button on the Manage lists page) and paste it in a chat, an issue or a note. Opening the link takes you to the list's team and opens the list in the panel, expanded.

A link only works for people who can see the list. If you copy the link to one of your **private** lists, partrack asks first: **Share and copy** shares the list with the team and copies the link; **Copy anyway** copies it as is — handy for your own bookmarks, but nobody else can open it.

Someone who follows a link to a list they can't open — it's private, archived, deleted, or in a team they're not in — sees a short explanation instead of the list. Ask the owner to share it (or a team admin to add you to the team). The owner of an archived list gets an **Unarchive and open** button.

## Doing things with a list

The panel's action bar offers verbs, and the set changes with the page you're on:

- **Check out** (always available) — withdraw the listed quantities from stock in one [general checkout](parts-inventory.md). A compact confirmation shows the totals ("14 parts, 1,024 pieces") and takes the checkout reason; rows without quantities are skipped. After checking out, the panel offers to **archive** the list — the physical pile is gone, so the list can sink too.
- **Add to cart** (on the Cart page, purchaser role) — push the list's quantified rows into the team cart in one step. Quantities remain editable in the cart afterwards.
- **Add from cart** (on the Cart page, purchaser role) — pull the cart's current contents *into* your list.

Operations never modify the list itself — it's a reference, not a queue.

## Ticking rows

Every row has a checkbox. Ticks are **saved**, not just a selection in your browser tab — so a pile you sorted on the phone is still ticked when you get back to your desk, on any screen. With nothing ticked, the action bar's verbs work on the whole list; tick some rows and they work on just those (every label shows the count, so you always know which).

Use the box in the header (or the selection menu next to it) to tick all rows, clear all ticks, or invert them; shift-click to tick a range.

## Sharing a list with the team

Open the panel's **⋯** menu and choose **Share with team** (or use the button on the **Manage lists** page). A shared list:

- shows up for **every member of the team** — in their panel's list switcher and on their Manage lists page under **Shared with team**, with your name on it;
- can be **worked by anyone**: teammates can tick and untick rows and add, remove or edit items (quantities and notes);
- stays **yours to manage**: only you can rename, archive, stop sharing or delete it. (A site admin can too.)

**Stop sharing** makes it private again; it disappears from your teammates' screens straight away. **Archiving** a shared list also stops sharing it — an archived list is always private — and un-archiving it leaves it private, so share it again if the team still needs it.

When several people work one list, each ticked row shows **who ticked it and when** (their initials, name and the time) — on the desktop and on the phone. Changes show up live everywhere the list is open, including teammates' phones mid-scan.

Because a shared list's ticks belong to the whole team, the whole-list actions — **tick all**, **clear all**, **invert**, and the phone's **Start fresh** — ask for confirmation first, since they change what everyone sees (and they tell you when they would undo ticks other people made).

## Managing lists

**Manage lists…** in the switcher dropdown opens a page with **My lists** — all your lists, including **archived** ones — and, below it, the lists teammates have **shared with the team** (in your order, with never-opened ones folded under **Other shared lists**). The search box filters both sections by list or owner name; the ☆ column pins and unpins; **Copy link** copies the list's link. Archive is the everyday way to put a finished list away (archived lists keep their contents and can be unarchived); **Delete** removes a list permanently. Neither touches parts or stock. Share, archive and delete are only offered on your own lists.

## Collecting with the phone

**Collect** turns the [phone scanner](scanning.md) into the fastest way to fill a list: point it at a pile of bags and each scan lands on the list — with your desktop panel tallying live as you go.

Start it from either end: the **Collect** tile on the phone menu (pick a list or create one on the spot — the picker shows your pinned lists first, then your own lists, then lists shared with the team, each most recently used first; with more than a handful of lists, a search box at the top finds one by name), or the **Collect on phone** button in the list panel's action bar when your scanner is connected. You can collect into a teammate's shared list just like your own.

- **Quantities are a per-list choice.** The first time you collect into a list, the phone asks whether to capture piece counts; the answer is remembered for that list. With counts on, barcodes that carry a quantity (DigiKey and LCSC bags encode one) use it automatically — repeat scans of the same part add up. A barcode without a count brings up a quick number pad; type a count or **Skip** to record the part without one. partrack never invents a quantity.
- **Unknown bags don't land on the list.** A bag that isn't in your catalog shows a card offering **Send to resolve queue** — it joins the normal [bulk-scan resolution](scanning.md) flow for later review on the desktop. Once imported, scan it again.
- **Collecting never touches stock.** Unlike a regular bag scan, Collect creates no inventory entries and writes no adjustments — the list is the only thing that changes.

## Filtering a pile with the phone

**Filter Parts** is Collect's inverse: instead of scanning bags *into* a set, you scan them *against* one. A delivery of 120 bags arrives and 40 belong to a build — instead of cross-checking a list by hand, hold each bag up to the phone and read the verdict:

- ✅ **In the set** — with the quantity needed, reference designators (build targets), the order line, or your list note.
- **≈ Approved substitute** — the bag isn't the exact part, but it's an approved substitute for one that is (build targets); it counts toward coverage.
- ✗ **Not in the set** — put it on the other pile.
- **? Unknown** — the barcode couldn't be read or the part isn't in the catalog.

Filter against **a list**, **a build** (its full demand: overrides, excluded designators, substitute selections, × build quantity), or one or more **orders** (matched by the exact ordered SKUs first). Start from the phone's **Filter Parts** tile, or push a list to the phone with the **Filter** button in the list panel.

The tally counts *coverage* — how many of the target's parts you've seen — and finishing shows the real product of a session: the **"never scanned"** list, the parts that should have been in the pile but weren't. Filtering is completely read-only: nothing is written to lists, stock, or orders; only a one-line summary lands in your activity feed.

Browsing a list on the phone (the **Lists** tile) also shows each part's stock on hand and storage location — handy when the question is "where do these live?" rather than "what's in this pile?".

## Picking a pile with the phone

**Pick** sorts an unsorted pile *onto* a list: scan each bag, and if the part is on the list its row is ticked off. A second bag of a part that's already ticked says **Already ticked** — a duplicate, put it on the same heap (on a shared list it also says who found the first one). Parts not on the list are never added. Parts without a barcode can be ticked by tapping them in the **Still to find** sheet.

Start it from the list on the phone (**Pick from a pile**) or with **Pick on phone** in the list panel. If the list still carries ticks, the phone asks whether to **Continue** or **Start fresh**; on a shared list, starting fresh clears everyone's ticks, so it asks once more.

Two people can pick the same shared list at once, each with their own phone: when both scan the same part at the same moment, exactly one gets **Ticked off** and the other **Already ticked**.
