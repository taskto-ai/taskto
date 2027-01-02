# The design system

The web app's look, and the system that keeps it whole: the tokens and the themes, the components
(seen together in [the gallery](#the-gallery)), [the layout rule](#the-layout-rule), [where styles
live](#where-styles-live), and how to [add a screen](#adding-a-screen), a component or [a
brand](#light-dark-and-the-brand). Every screen is built from these: a screen that needs something
they don't have adds it to them, not to itself.

The app uses a cream page, dark green ink and leaf green for the primary action. Bricolage Grotesque
sets page titles and section headings apart from the Inter text of lists, forms and controls.
Soft rules divide the page. Controls have a stronger edge so their boundaries stay visible.

## Tokens

Every value the app's stylesheets use comes from a token, in two layers, in `web/src/ui/`:

1. **Scales** (`tokens.css`): space, type sizes and the type roles built from them, radii, control
   heights, elevation, motion, stacking and page widths. They are the same in every theme.
2. **Colour roles** (`themes/`): what a colour is for (a ground, a level of text, a status),
   never what it looks like, each written once as `light-dark(light, dark)`. Their values are a
   brand's: `themes/mint.css` is the default and the only one the app ships.

`web/src/ui/index.css` declares the cascade layers and imports the files. The first `@layer` a
browser meets fixes that layer's place, so the order holds only if the statement comes before any
rule in a layer. Two things guarantee it. `web/index.html` declares the same order in a `<style>` in
its head, ahead of every stylesheet: a production build links the stylesheets of shared chunks (a
component's `@layer components { … }`) before the entry's, so no import order alone can put
`index.css` first. And `index.css` is the first import of `web/src/main.tsx`, so that within the
entry's own stylesheet the tokens come before anything else. `web/src/ui/tokens.test.ts` fails when
the page's statement is missing, comes after a stylesheet or differs from `index.css`'s, and when
anything else is `main.tsx`'s first import; so does `css-check`. The order is written twice, in
`web/index.html` and in `ui/index.css`: change the two together (the browser keeps the first one it
meets).

| File | Layer | What |
|---|---|---|
| `index.css` | | `@layer tokens, themes, base, components, screens;` and the imports |
| `tokens.css` | `tokens` | the scales; and, in no layer, the switch of `color-scheme` by `data-theme` |
| `themes/mint.css` | `themes` | the default brand's colour roles, on `:root` |
| `themes/harbor.css` | `themes` | a sample second brand, not imported by the app (see below) |
| `legacy.css` | `tokens` | the older `--tt-*` names, as aliases of the roles and scales |
| `a2ui.css` | none | the apps renderer's `--a2ui-*` variables, set from the roles |
| `roles.ts`, `contrast.ts` | | the list of colour roles and the pairs they allow, as data for the tests and the gallery |

A later layer wins over an earlier one whatever the specificity, and a rule in no layer wins over
every layer. `base` holds the elements (`ui/base.css`), `components` one file per component (plain
CSS), and `screens` what only one screen needs; the screens' stylesheets are in no layer until each
screen is rebuilt ([Where styles live](#where-styles-live)). Two things stay out of the layers on
purpose: the apps renderer injects its defaults (`:where(:root) { color-scheme: light dark;
--a2ui-… }`) in no layer, so the `color-scheme` switch and `a2ui.css` would lose to them from
inside one.

**The naming rule.** `--<kind>-<name>`, with the kind one of `color`, `space`, `text` (a size),
`type` (a role), `font`, `tracking`, `radius`, `control`, `shadow`, `duration`, `ease`, `z` and
`width`. Nothing but a colour role starts with `--color-`, and a colour is only ever a role: a scale
that needs one (a shadow, the lift) takes it from a role. **No colour literal is written outside
`web/src/ui/themes/`**: `web/scripts/css-check.mjs` fails on a hex colour, a colour function or a
named colour in any other stylesheet's declarations.

**The older names.** What is left of the old stylesheets (the base's element rules in
`ui/base.css`, the logo's proportions, and Markdown outside the knowledge base) still uses `--tt-surface`, `--tt-fg`, `--tt-radius` and a few
others. `legacy.css` keeps each such name as an alias of its role or scale (`--tt-surface:
var(--color-surface)`), and only those: `css-check` fails on an alias nothing reads (so a deleted one
can't come back unread). A test checks that each remaining alias resolves against the current
palette and scales. New CSS uses the roles and scales. The file goes with the last old rule.

### The scales

| Scale | Steps |
|---|---|
| Space | `--space-1` 4px, `-2` 8, `-3` 12, `-4` 16, `-5` 20, `-6` 24, `-8` 32, `-10` 40, `-12` 48, `-16` 64 |
| Type sizes | `--text-xs` 12px, `-sm` 13, `-md` 14 (the interface), `-lg` 16 (reading), `-xl` 20, `-2xl` 24 |
| Radius | `--radius-sm` 6px (a tag), `-md` 10 (a control, a card), `-lg` 14 (a dialog), `-pill`. The old rules' 8px lives on only as `--tt-radius`, for what the old stylesheets still draw (the base's fields, Markdown outside the knowledge base) |
| Control height | `--control-sm` 28px, `--control-md` 36, `--control-touch` 44 (the touch target) |
| Elevation | `--shadow-lift` (the message box), `--shadow-pop` (a menu, a popover), `--shadow-dialog` |
| Motion | `--duration-fast` 120ms, `-base` 160, `-slow` 240; `--ease-out`, `--ease-in-out`; all of it stops under `prefers-reduced-motion` |
| Stacking | the `--z-*` levels, below |
| Width | `--width-reading` 760px (the measure of running text and of a form's field), `--width-field` 560px (the same in [settings](#a-settings-page)), `--width-list` 1,040px (the most a document's video or audio takes), `--width-sidebar` 232px; a page and a conversation take the whole width the shell leaves, a conversation's prose takes at most the reading measure and its chat box at most the list measure; a board is the window's width, its columns at least `--width-board-column` 248px |

### Stacking

Bottom to top. A modal `<dialog>` and a popover are in the browser's top layer, above every level
here, so a dialog, a menu or a tooltip built on them sets no `z-index` at all: these levels are for
what is positioned on the page.

| Level | Value | What belongs there |
|---|---|---|
| `--z-sticky` | 10 | a header or a bar that sticks while its page scrolls |
| `--z-sidebar` | 20 | the sidebar on a wide screen or a tablet |
| `--z-scrim` | 25 | the shade behind the drawer on a phone: over the page, under the drawer |
| `--z-drawer` | 30 | the sidebar as a drawer on a phone |
| `--z-overlay` | 40 | what floats over the page without the top layer: a menu or a popup placed by hand |
| `--z-toast` | 50 | a tooltip, a guard that must stay seen |
| `--z-skip` | 100 | the skip link, above everything when it has the focus |

The toasts are popovers, so they need no level. `toast()`'s sit at the bottom at the end side. A
`PinnedToast` is one line at the top centre (under the app bar on a phone, where it may wrap), on
the text's colour like a tooltip so it stands out in both themes, and never covers a message box at
the bottom.

The old stylesheets' own numbers (the offline guards' 50) stay as they are
until those screens move onto these levels. A test keeps the levels in this order and `--z-skip` at
or above every `z-index` in the stylesheets.

### The type roles

A type role is a `font` shorthand (weight, size / line height, family), used as
`font: var(--type-ui)`. The interface is 14px and what people read (a document, the chat) 16px.
Page titles and section headings use Bricolage Grotesque with `--tracking-display`. Their sizes
follow the available inline space in the header and page, including in split panes. The ranges
below assume a 16px root. Dense sections, lists and fields keep their own fixed type roles.

| Role | Face | Size / line | Weight | For |
|---|---|---|---|---|
| `--type-page` | Bricolage Grotesque | 27–36 / 1.2 | 730 | `PageHeader` title |
| `--type-page-section` | Bricolage Grotesque | 18–22 / 1.25 | 690 | `Heading` at section size inside a `Page` |
| `--type-display` | Bricolage Grotesque | 24 / 30 | 750 | standalone display headings |
| `--type-title` | Bricolage Grotesque | 20 / 26 | 700 | a dialog's or a panel's title |
| `--type-pane` | Bricolage Grotesque | 16 / 24 | 700 | the title of a list beside what it opens (`PaneHead`) |
| `--type-section` | Inter | 16 / 24 | 600 | compact sections and table captions |
| `--type-reading` | Inter | 16 / 26 | 400 | documents, messages |
| `--type-ui`, `--type-ui-strong` | Inter | 14 / 20 | 400, 600 | the interface: labels, controls, lists |
| `--type-small` | Inter | 13 / 18 | 400 | secondary text, metadata |
| `--type-caption` | Inter | 12 / 16 | 400 | captions, counts |
| `--type-code` | JetBrains Mono | 13 / 20 | 400 | code, paths |

Every screen in the shell sets its text by these roles. The old base's 15px text and heavy
display-face headings reach only the older Markdown (a coding agent's steps, a note in a chat, a card's
description and comments) and a bare element a screen writes itself, which is why a screen's heading is `Heading`.

### The colour roles

The roles of the default brand. The website is light only; the dark side is the app's own, grown
from the website's night (`#111110`, which is also its terminal's ground), with bright mint on it.
The old name each replaces is in brackets.

| Role | Light | Dark | For |
|---|---|---|---|
| `bg` (`--tt-canvas`) | cream `#faf8ef` | night `#111110` | the page |
| `bg-sunken` | sage `#eceee4` | `#181816` | the sidebar, a board's columns, quiet bands |
| `surface` (`--tt-surface`) | white | `#1b1b19` | cards, inputs, menus |
| `surface-own` | sage | `#262624` | the person's own message |
| `paper`, `paper-ink`, `media` | white, near-black, black | the same | a QR code or a signature (dark ink on light paper, to be read); the ground behind a camera's picture |
| `hover`, `selected` | ink at 5% / 8% | cream at 7% / 12% | tints laid over a ground: under the pointer, and a control that is pressed (the current row of a list is `accent-soft`) |
| `scrim`, `shadow` | ink at 42% / 35% | black at 60% / 80% | under a dialog; the colour of the shadows |
| `text` / `text-soft` / `text-muted` | ink `#132f21` / `#354b3e` / `#53645a` | cream / `#d6d3cc` / `#aba89f` | the three levels of text |
| `border` (`--tt-line`) | `#dcdfd2` | cream at 14% | hairlines between things |
| `border-strong` (`--tt-line-strong`) | `#6d7a70` | `#8a877f` | the edge of a control (3:1) |
| `rule` | ink | cream at 24% | a rule that sets the page apart |
| `accent`, `accent-hover`, `on-accent` | leaf `#145736`, `#0f452a`, white | `#4cefa8`, `#6bf5b8`, `#111110` | the primary button: leaf with white on it (dark: mint with night on it) |
| `accent-edge` | leaf `#145736` | `#1fc98a` | primary button edge and selection marks |
| `accent-soft` | soft leaf `#d8e9ce` | mint at 14% | the current item of the side navigation, the rail, the drawer, the settings menu, a list and a tree (a tab keeps its ink underline) |
| `focus` | leaf `#145736` | mint | the focus ring (2.5px, offset 2px) and any thin line meaning "current" |
| `link` | leaf `#145736` | mint | links |
| `node`, `node-edge` | mint, `#1fc98a` | the same | the agent's dot and its ring |
| `logo` (`--tt-logo-dot`, `--tt-logo-fold`) | `#00a86b` | the same | the logo's green, in the logo only |
| `success`, `success-soft` | `#006b45`, `#dcfceb` | mint, mint at 14% | live, done, saved |
| `warning`, `warning-soft` | `#9a4700`, `#fbeccb` | `#ffb04d`, at 15% | due soon, a draft |
| `danger`, `danger-soft`, `on-danger` | `#b42318`, `#fde5e1`, white | `#ff8a82`, at 15%, night | overdue, errors, what deletes |
| `info`, `info-soft` | `#1c4f9c`, `#e1ebfa` | `#9cc2ff`, blue at 16% | information |
| `neutral`, `neutral-soft` | `#53645a`, `#e4e8dc` | `#aba89f`, cream at 4% | what is off or inactive |
| `label-<hue>`, `label-<hue>-soft` | see the contrast table | | a board label, by a hue picked from its name: `green`, `blue`, `violet`, `pink`, `amber`, `teal` |
| `provider-sky` | `#0b5a78` | `#8fdcff` | OpenCode's section in a menu; the other providers use label roles ([Logos and colours of providers](#logos-and-colours-of-providers)) |
| `column-todo`, `-doing`, `-review`, `-done` | `#2f6fde`, `#b86e00`, `#7c5ce0`, `#0e8a58` | `#7aa7ff`, `#ffb04d`, `#b9a5ff`, mint | the dot beside a board column's name |
| `diff-add`, `diff-add-soft`, `diff-add-text`; `diff-del`, `diff-del-soft`, `diff-del-text` | `#a9e8c0`, `#e2f6e9`, `#0a3d22`; `#f6b9b2`, `#fde8e5`, `#5a0e07` | green and red at 34% and 14%, `#e1fcee`; red at 36% and 15%, `#ffe6e3` | a document history's diff: the soft role is a changed line, the plain one the words that changed inside it, the text role is the text on both (4.5:1, checked on every ground); the meaning is also in the markup (`ins`, `del` and a hidden word), never in the colour alone |

Each is `--color-<role>`. Colour is spent where it says something: a status, a label, a column's
kind, the primary action and the agent. It is not decoration.

**On a control, green is for the main action and the selected item, and nothing else.** The screen's
primary button and the item that is current or chosen take the accent roles. A text button, a
menu and its items, an icon button and a quiet notice are ink (`text`, `text-soft`, `text-muted`) on a neutral ground,
with `danger` for what deletes. Links in text, the focus ring, success and the agent's dot keep the
roles the table gives them. They are not a reason to colour another control green.

### Light, dark and the brand

**Light or dark** is the page's `color-scheme`: the system's (`light dark`, with no script) unless
the person picked one in the account menu, which sets `data-theme="light"` or `"dark"` on `<html>`
(`web/src/theme.ts`, which keeps the choice in this browser only). Every role is written once as
`light-dark()`, so the same block serves both.

**The brand** is `data-brand` on `<html>`, beside `data-theme` and independent of it: absent, the
default (mint, on `:root`); `data-brand="harbor"`, the brand in `themes/harbor.css`. A brand file
is one rule, `:root[data-brand="<name>"]`, in `@layer themes`, that sets every colour role, both
sides, and nothing else: no scale, no other property. Its attribute selector outranks the default's
`:root` in the same layer, whatever order the files load in. To add a brand:

1. Copy `themes/harbor.css` to `themes/<name>.css`, change the selector, and set every role.
2. Add the name to `BRANDS` in `web/src/ui/roles.ts`.
3. Run `pnpm --filter @taskto/web run test`: it fails on a missing role, on any property that is
   not a role, and on every pair of `contrast.ts` under its minimum, in light and in dark.
4. Import the file where the brand is used (the app imports only the default today) and set
   `data-brand`.

`themes/harbor.css` (cool paper, navy ink, a signal blue that is never the warning colour) is the proof that a swap changes the
roles and nothing else: the app doesn't import it and has no brand picker; the tests load it, and
so does the gallery, whose brand switch shows every component in it. `THEME_COLOR` in `theme.ts`, the `theme-color` metas and the
manifest are the default brand's ground.

### How the leaf and the mint are used

**Leaf is the action on light grounds, mint is the agent.** The primary button is the website's:
leaf with a white label, 8.6:1, and 11.0:1 on the hover fill. Leaf against the page is 8.1:1.

- Links and focus rings use leaf too. Success text keeps its own green (`#006b45`). In dark mode
  the action, links, focus and success all use mint (12.8:1 on night).
- Mint against the cream page is only 1.4:1, so in the light theme it is a fill inside a drawn
  edge: the agent's dot and the paper planes, which take it from `node`.
- The logo's green (`#00a86b`) belongs to the logo alone.
- **The AI's dot** is the website's node: mint with the mint edge as a ring. It marks what the
  agent did (the dot before a tool line in a conversation) beside words that say it, so it never
  carries a meaning alone. A dot that must be seen on its own (the inbox's unread mark, the app
  builder's change mark) is ringed in ink.

### Contrast

The pairs the roles allow are data, in `web/src/ui/contrast.ts`: which roles may be drawn on which
grounds (a ground may be a tint laid over another, such as the selected tint on a column), and the
minimum, 4.5:1 for text and 3:1 for a control's edge, the focus ring and a mark seen on its own.
`web/src/ui/tokens.test.ts` computes every pair (WCAG 2.x relative luminance) from the token files'
values, for every brand, in light and in dark, and fails under the minimum. A screen that puts a
role on a ground not listed adds the pair there first.

The six grounds below are the page, sage, surface, own message, selected tint on sage and
soft leaf on sage, in that order (in dark, their counterparts).

| Light theme | Page | Sage | Surface | Own | Selected | Soft leaf |
|---|---|---|---|---|---|---|
| `text` | 13.6 | 12.3 | 14.4 | 12.3 | 10.6 | 11.3 |
| `text-muted`, `neutral` | 5.9 | 5.4 | 6.3 | 5.4 | 4.6 | 4.9 |
| `link`, `focus` | 8.1 | 7.3 | 8.6 | 7.3 | 6.3 | 6.7 |
| `success` | 6.2 | 5.6 | 6.6 | 5.6 | 4.9 | 5.2 |
| `danger` | 6.2 | 5.6 | 6.6 | 5.6 | 4.8 | 5.2 |
| `warning` | 6.0 | 5.5 | 6.4 | 5.5 | 4.7 | 5.0 |
| `info` | 7.5 | 6.8 | 7.9 | 6.8 | 5.8 | 6.2 |
| `border-strong` | 4.2 | 3.8 | 4.5 | 3.8 | 3.3 | 3.5 |
| `accent-edge` | 8.1 | 7.3 | 8.6 | 7.3 | 6.3 | 6.7 |

Column dots on sage measure 4.0 for todo, 3.4 for doing, 4.0 for review and 3.7 for done.

Dark:

- `text` 17.8 / 16.8 / 16.3 / 14.3 / 12.0 / 12.2; `text-muted` and `neutral` 7.9 / 7.5 / 7.3 / 6.4 / 5.3 / 5.4;
- mint as text (`link`, `success`, `focus`) 12.8 / 12.0 / 11.7 / 10.3 / 8.6 / 8.8;
- `danger` 8.3 / 7.8 / 7.6 / 6.6 / 5.6 / 5.7; `warning` and `info` 10.4 / 9.8 / 9.5 / 8.4 / 7.0 / 7.1; night on danger 8.3;
- the edge of a control: 5.3 / 5.0 / 4.8 / 4.2 / 3.5 / 3.6;
- a column's dot on stone, at least: todo 7.4, doing 9.8, review 8.4, done 12.0.

A status and a label on their own soft ground (on a card / a column / the page; the light soft
grounds are opaque, so one number):

| Pair | Light | Dark |
|---|---|---|
| `success` on `success-soft` | 6.0 | 8.4 / 8.8 / 9.5 |
| `warning` on `warning-soft` | 5.5 | 6.9 / 7.2 / 7.8 |
| `danger` on `danger-soft` | 5.5 | 5.8 / 6.0 / 6.5 |
| `info` on `info-soft` | 6.6 | 7.3 / 7.6 / 8.2 |
| `neutral` on `neutral-soft` | 5.1 | 5.6 / 5.9 / 6.4 |
| `label-green` `#00633f` on `#d5f7e4` (dark `#7df7c1` on mint at 16%) | 6.4 | 9.0 / 9.3 / 10.1 |
| `label-blue` `#1c4f9c` on `#dfe9fa` (dark `#a9c9ff` on blue at 18%) | 6.5 | 7.6 / 7.8 / 8.5 |
| `label-violet` `#5334a3` on `#e9e3fa` (dark `#cbbcff` on violet at 20%) | 7.0 | 7.3 / 7.6 / 8.2 |
| `label-pink` `#972159` on `#fae1ec` (dark `#ffb0d2` on pink at 17%) | 6.4 | 7.6 / 7.9 / 8.6 |
| `label-amber` `#7a4a00` on `#f9eac6` (dark `#ffd27a` on amber at 16%) | 6.3 | 8.4 / 8.8 / 9.5 |
| `label-teal` `#0b5f5a` on `#d5f1ee` (dark `#8be6de` on teal at 15%) | 6.3 | 8.6 / 8.9 / 9.6 |

Text of every kind meets 4.5:1, a placeholder (`::placeholder` is `text-muted`, 6.3 light and 7.3
dark on a field) and an app's validation message (`--a2ui-textfield-color-error` is `danger`:
6.2 / 6.6 light, 8.3 / 7.6 dark on the page / the field; the renderer's own `red` was 4.0 and 4.3).
A field's focus is the ring, not a change of its border, so an invalid field (whose border is the
error's) shows it too: `.ui-app .a2ui-textfield:focus-visible`, 8.1 light and 12.8 dark.

When you change a colour, the test checks the pairs again; a literal that "looks close" is how a
dark-mode badge ended up white on salmon.

## Where styles live

| Where | Layer | What |
|---|---|---|
| `web/src/ui/index.css` | | the layers' order and the design system's files ([Tokens](#tokens)) |
| `web/src/ui/base.css` | `base`, and two parts in none | the elements (the page, headings, links, the focus ring, form fields) and three utilities (`tt-muted`, `tt-small`, `tt-error`); in no layer, what reaches every element on purpose and the touch screen's checkbox rules (below) |
| `web/src/ui/<Name>.css` | `components` | a component's rules, beside `<Name>.tsx`, which imports it |
| `web/src/<screen>/<Name>.css` | `screens` | a screen's own layout, beside the screen's components, which import it (`boards/boards.css`, `settings/Settings.css`) |
| `web/src/legacy-shared.css`, `web/src/markdown.legacy.css` | none | the old stylesheet's rules that something still uses: the logo's proportions (`BrandLogo.tsx`), and the Markdown of a coding agent's steps, a note in a chat, a card's description and its comments (documents and the agent's replies use `ui-prose`). Nothing new goes in; each goes when its last user moves onto the components |
| `web/src/styles.css` | | the list of `@import`s of the old stylesheets, in the order of the cascade, and nothing else |

`web/src/main.tsx` imports `ui/index.css` first and `styles.css` after the fonts; components and
screens import their own stylesheets. Nothing outside `index.css` declares a layer's place:
`index.css` sets the order, `@layer tokens, themes, base, components, screens`, before any file uses
one.

**The old stylesheets only shrink.** The one stylesheet the app had before its design system was
split into the files `styles.css` lists, which `css-check`'s `OLD_STYLESHEETS` names in their order.
A new stylesheet is never added to the list: its module imports it, and it puts its rules in a layer
(`components`, `screens`). `css-check` fails when a stylesheet under `web/src/` is loaded no way or
more than one way, when the list is not exactly `OLD_STYLESHEETS` as plain `@import`s, when an old
stylesheet declares a layer, and when a rule names an old `tt-` class that no module uses any more
([The stylesheets](#the-stylesheets)). So when a screen stops using an old class, its rules are
deleted in the same change, and when an old file's last rule goes, the file goes with its lines in
`styles.css` and `OLD_STYLESHEETS`.

**Why the old rules are still in no layer.** They were one file, where two rules of the same
specificity are settled by which comes later; the list keeps the order they had (base, the shared
rules, then the screens), and each file keeps its rules in their old order. In no layer, an old rule
beats every component's rule whatever the specificity, so a screen moves onto a component by taking
the old class off the element, never by adding a component's class beside it. `ui/base.css` is
mostly in `base`, so a component wins over an element's defaults by the layer alone; two parts stay
in no layer:

- what reaches every element on purpose, components included (`EVERYWHERE` in `css-check`):
  border-box sizing, the selection's and the scrollbars' colours, the caret, the search field's
  clear button, and 16px text in a field in a narrow window, which keeps iOS from zooming in on
  focus (`--tt-text-no-zoom`, an alias of its own, not a step of the type scale);
- on a touch screen, the rules that make a checkbox or a radio the box alone and its label the
  target.

Both opt the design system's elements out ([The old stylesheets' rules leave them
alone](#components)). The apps renderer's styles are in no layer too, and so are the rules in
`ui/a2ui.css` that override them ([The apps renderer](#the-apps-renderer)).

**Changing the order.** Moving a rule to another file, or into a layer, can change which rule wins
on an element. Before such a change, list every pair of rules that could meet on one element and set
a property in common, and work out each pair's winner before and after: first by layer (no layer
over `screens` over `components` over `base` over `themes` over `tokens`; turned round for
`!important`), then by specificity, then by order, which settles only rules of the same layer and
specificity. A rule moved between named layers (from `base` to `screens`, say) can go from losing
to winning against a rule in `components` whatever their specificities. Then compare `make screens`
before and after.

**Tokens only, in the design system.** Under `web/src/ui/`, apart from the files that define the
tokens (`tokens.css`, `themes/` and `legacy.css`), a font size, a spacing value (`margin`,
`padding`, `gap`), a radius, a shadow or a duration is a token, never a literal: `css-check.mjs`
fails on `padding: 0.5rem` there and passes `padding: var(--space-2)`. The few literals no scale
has (`0`, a `1px` hairline, `100%`, `50%` for a circle) are allowed, each with its reason in the
script's `SCALE_LITERALS` (`-1px` too, a hairline the other way); `env()` (the safe areas) and
unitless numbers (a line height, a factor) are not lengths, but a fallback, in `var()` or `env()`,
is checked like the rest. A custom property a component sets is held to the same rule, since it is
used where the check can't see (its sizes and times; a percentage, a share of something, is not on
a scale); `LOCAL_LITERALS` names the few that may hold a literal, with the reason (the apps
renderer's own padding and chip size, in `a2ui.css`). In the files that define the tokens only the
definitions may hold a literal: a rule placed there is checked like any other. A value off the
scales that `base.css` had is an alias in `legacy.css` (`--tt-text-body: 15px`). The screens' older
files are not held to this until they are rebuilt.

## The stylesheets

Every stylesheet under `web/src/` is global, so a class name is shared by the whole app: declaring a
name a second time silently changes the first screen that used it (a code sample's grid once made
every highlighted word of a search result a row of its own). `web/scripts/css-check.mjs`, run by
`make check` and CI, reads every `.css` file under `web/src/` and fails when a `.tt-` or `.ui-`
selector is declared twice at the top level, in one file or in two (inside `@layer` blocks counts as
the top level; a state or a screen size goes in another at-rule block; two different things get two
names), when a `tt-` or `ui-` class a component's `className` uses has no rule, when a colour literal is
written outside `web/src/ui/themes/`, and when a size, a space, a radius, a shadow or a duration is
a literal under `web/src/ui/` ([above](#where-styles-live)), and, the other way round, when a rule
names an old `tt-` class that no module mentions (a rule left behind when its screen moved: it goes;
the app's modules and the end-to-end harnesses under `web/e2e/` count; only the old classes, since a
component's `ui-` class can be built from pieces the check can't see, and an old class a module
builds from pieces goes in `BUILT_FROM_PIECES`, with where), and when an old `--tt-*` alias in
`ui/legacy.css` is read by nothing.
A class that is deliberately an unstyled hook goes in the script's `UNSTYLED` list, with the
reason. It reads class selectors (not an attribute selector's
value), a component's `className`, and the strings of a lookup table in capitals
(`const HEALTH_CLASS = { ok: 'tt-ok' }`); a class built from pieces is not seen, and the header of
the script says what else it can't.

## Components

The components every screen uses are in `web/src/ui/`, a file per component (with the few parts
that only make sense with it: `ButtonLink` in `Button.tsx`, `Row` in `Rows.tsx`, `MoreMenu` and the
menu's items in `Menu.tsx`, `useConfirm` in `ConfirmDialog.tsx`), its stylesheet beside it in
`@layer components`, and `ui-` class names.

- Controls: `Icon`, `Button` and `ButtonLink`, `IconButton`, `Tooltip`, `InfoTip`, `StateMark`, `Field` with `Input`,
  `Textarea`, `Select` and `FileDrop` (with `useFileDrop`), `Checkbox`, `Switch`, `SegmentedControl`, `Badge`, `Label` (and
  `labelHue`, the hue a label's name picks), `Avatar`, `AgentDot`, `ProviderMark`, `Skeleton`, `Spinner` and
  `VisuallyHidden`.
- Structure: `Page`, `PageHeader`, `PaneHead` (with `PaneLink` and `PaneMore`), `Heading`, `GroupLabel`, `Details`, `Disclosure`, `Toolbar`, `Panel`, `Rows` and
  `Row`, `Table`, `ScrollRegion`, `CodeBlock`, `Tabs`, `EmptyState` and `Notice`.
- Overlays: `Menu`, `MenuButton`, `MenuSection` and `MoreMenu`, `Dialog`, `ConfirmDialog` with `useConfirm()`,
  `Drawer`, and `toast()` with its `Toaster`. `PinnedToast` is a toast that stays until its owner
  takes it away, for a message that needs an answer (the update prompt): it is apart
  from the stack, is announced once, and follows an open dialog like the others.

A screen imports each file directly (`../ui/Button`); there is no index file. A screen doesn't write
a `<button>`, an `<input>`, a `<select>` or a `<textarea>` of its own:
`web/scripts/controls-check.mjs`, run with css-check (`pnpm --filter @taskto/web run css`), fails on
one written outside `web/src/ui/`, found by parsing each module. Its `ALLOWED` list names the few
files that may keep one, how many and why: the camera of an app's photo field, which only an
`<input type="file" capture>` opens; a read-only checkbox in a rendered document; and a board's card, whose whole surface is the button
that opens it.

- **One height per size.** Buttons, fields, selects and segmented controls of one size are one
  height (36px regular, 28px small), so they line up in a row; on a touch screen every one of
  them is 44px.
- **States are designed.** Hover, focus (the ring), pressed, disabled (a look of its own on the
  neutral ground, never half-opacity) and, where they apply, loading and invalid.
- **The old stylesheets' rules leave them alone.** The old stylesheets (those `styles.css` lists) are mostly in no layer, so a rule of theirs
  that can match an element wherever it is would beat every component's own style: one by an
  element's name (`h1` to `h3`, `p`, `code`, `pre`, `kbd`, `samp`, `a`, `button`, the fields, a
  checkbox's or a radio's label, also under `pointer: coarse`, `fieldset`), by a state or a
  pseudo-element alone (`:focus-visible`, `::placeholder`), by an attribute alone, by `*` or by
  `:is()`, or under what wraps every page (`#root`, `#tt-main`). Every
  element a component draws has a class that starts with `ui-` (a control's native element also
  has `ui-control`), and each of those rules skips such elements: its subject carries
  `:not(:where([class^="ui-"], [class*=" ui-"]))`. `:where()` adds no specificity, and the
  screens' own elements have no `ui-` class, so they are styled exactly as before. In
  `ui/base.css`'s `@layer base` a component wins where both set a property; the opt-out stays
  there too, for what only the base sets ([Where styles live](#where-styles-live)). Each component
  draws its own focus ring (`--line-focus` in `--color-focus`, 3:1 on every ground). `css-check`
  fails on such a rule outside `web/src/ui/` or in `web/src/ui/base.css` without it, unless its `EVERYWHERE` list allows the
  selector, only for the properties it names, with the reason. `web/src/ui/elementRules.test.tsx`
  draws every component (each gallery, and the overlays open) and fails when an element a
  component draws has no `ui-` class or a rule of an old stylesheet reaches one;
  `web/src/ui/controlRules.test.tsx` checks the controls the same way, and that no rule names a
  `ui-` class outside `:where()`. A rule scoped by an old container (`.tt-x h2`) still reaches a
  component put inside that container: a rebuilt screen leaves the container behind. Both tests
  read every old stylesheet (`oldStylesheets()`, the files `styles.css` lists), not the list.
- **What reaches every element on purpose** (`EVERYWHERE`): the page's `html` and `body`, border-box
  sizing, the scrollbars' and the selection's colours, the search field's clear button, and two
  rules for every field: the caret's colour, and 16px text in a window under 48rem (it keeps iOS
  from zooming in on focus), with a mouse too. A field then has 16px text beside 14px buttons; its
  height is set by the control scale, not by its text, so a row still lines up. (On a touch screen
  a field's text is 16px in any window.)
- **Headings.** `PageHeader` uses `--type-page`. Use `Heading` for a screen's own headings.
  Set `level` for the outline and `size` for the appearance. The default `section` follows
  the available width inside `Page` and stays compact elsewhere. Choose `subsection` for a
  small group, `title` for a panel or dialog, and `display` for a standalone heading.

- **One style of group label.** The name above a group of items (the sidebar's pinned apps, a
  menu's groups, a settings area's groups, a gallery specimen's caption) is `GroupLabel`:
  `--type-caption` at weight 600 in `--color-text-muted`, in the sentence case of the text it
  shows, with no capitals and no added tracking. A screen adds only the spacing around it, through
  a class of its own beside `ui-group-label`, and the group's list or fieldset is named by it
  (`aria-labelledby`). `web/src/ui/GroupLabel.test.tsx` fails when `text-transform` or
  `letter-spacing` comes back to it, and no stylesheet under `web/src/` uses
  `text-transform: uppercase`.

- **A line of details is spaced, never dotted.** The facts under a title ("3 records", "Gallery",
  "published 9 Dec") are the items of `Details`: each in a span of its own, `--space-3` apart,
  wrapping between items and never inside one unless a single item is wider than the line. No
  string or component joins them with a middle dot (or any other separator character): a fact is
  its own translation key, so a language orders and words each one, and two facts that read as one
  sentence ("Live, version 1", "Shared by Eve, read only") are one key written as a sentence. After
  every item but the last, `Details` writes a visually hidden `common.detailsSeparator`, so a
  screen reader pauses between facts and the text copies as a list. The separator
  has a `position: relative` span of its own, so it stays in its line and never gives the pane around
  a long page a second scrollbar. The item itself isn't positioned, or its text would lie over the
  link that covers a whole row (`web/e2e/details.browser.tsx`). The spacing is a logical
  `gap`, so a right-to-left language reads the facts from the right. A title or a native `<option>`
  can't hold markup: write it as a sentence or with a colon. The
  one exception is the command palette's key list ("↑↓ to move · Enter to open"), which is a list
  of keys, not facts, in `palette.hint` and `palette.hintInPlace`. A page's `document.title` joins
  its parts with an en dash. `web/src/i18n/middleDots.test.ts` fails on a `·` in a locale string
  (except those two keys) or in any component, and `web/src/ui/Details.test.tsx` checks the items,
  the hidden separator and the stylesheet.

### The agent's replies

A reply is `ReplyMarkdown` (`web/src/conversations/ReplyMarkdown.tsx`): `Markdown` with the `document`
look, set closer for a chat, and with `drawings`, the parts only a reply has. A document, a card, an app,
a skill and a public page pass no `drawings`, so they keep their plain code, quotes and tables.

- **Code** is a `CodeBlock`: the language's name, a Copy button and highlighting. The highlighter
  (`web/src/ui/highlight.ts`) and each language are chunks of their own, loaded when a block names a
  language. Until they arrive, and for a language nobody knows, the code is plain. It also stays plain past
  20,000 characters, 2,000 characters in a line, 2,000 parts (some 250 dense lines) or about 25 ms of
  reading. The time is approximate: the clock is read between the parser's steps, and never in the first
  500 characters. One block then costs about 50 ms on a desktop, and 82 ms for the worst text tried. The
  coloured code goes in as one new element: React takes seconds to put thousands of parts in place of a
  text inside the same one.
  It draws elements from the parsed code, never HTML. The tags and colours are the code editor's
  (`web/src/ui/syntax.ts`), and added and removed lines of a diff take `success` and `danger`.
- **While a reply streams**, the block still being written stays plain and is highlighted when its
  closing fence arrives or the reply ends. A finished block is not drawn again
  (`web/src/conversations/replyMarkdown.test.tsx`).
- **A selection in code stays** while more code arrives and when its fence closes: the plain text on the page
  is edited only where it differs, since writing it whole clears the selection. Colour waits until
  the selection leaves the block.
- **When a reply is saved** its message changes key, from `live` to its entry's, but keeps its place on the page:
  the focus, the selection and the scroll of its code stay (`web/src/conversations/identities.ts`). Only the
  first message saved since may take that place, and only if it is a reply that begins with the live
  one's words and has its tools. Otherwise it is drawn as a new message, and so is the next live one.
- **A drawing** is a closed `svg` fence, a closed `xml` fence whose root is `<svg>`, or a raw `<svg>…</svg>` that
  stands on lines of its own at the top level of the reply, also right under a line of words when every mark in
  that paragraph is plainly closed (`Here is your **penguin**:`), and not under a link or an open mark. Indented markup is code as ever. It is a `Drawing`
  (`web/src/conversations/Drawing.tsx`): Preview or Code, Copy (the source as written), Download (the checked
  picture that is shown) and Expand, in the code block's frame. The
  picture is on white in both themes, so dark lines on no background show at night. It is named by its own
  `<title>`, or its `aria-label`, as plain text of 100 characters at most, the ellipsis included.
- **While a drawing is written** its frame shows a placeholder, already the size the opening tag asks for, so nothing
  below it moves when the picture arrives. Raw markup would only be noise that jumps away, and Code shows it to who
  wants it. The first characters of a possible drawing are held back until they can be told from words. A drawing
  is drawn once, and stays the same picture when more text arrives, the reply is saved or the stream reconnects.
- **A chart, numbers or a table** is a closed `taskto-view` fence whose JSON is valid ([the format](architecture.md#charts-numbers-and-tables-in-a-reply)).
  It is a `ReplyView` (`web/src/conversations/ReplyView.tsx`): Preview or Code and Copy (the source as written) in the
  code block's frame, drawn with the apps' `ChartView` and `StatTile` and the library's `Table`. Numbers and ISO dates,
  months and weeks are written as the person reads them. Every name on a chart's axis shows, slanted when they
  don't fit side by side (a name over 24 characters is shortened); only when there are too many for that, more than
  about 14, do a few show. **Show data** opens the numbers as a table under the chart. A single series shows its name
  too. A zero is a thin mark on the zero line, the smallest value beside it is a taller one, and a missing value is a gap, which a line under the chart says; in a
  stack neither adds anything, and the line points to the data. A table shows its first 20 rows and a button for all, and
  scrolls sideways in its own place. While one is written its frame shows a placeholder.
- **What can't be drawn** (cut, broken, or past a limit) is a plain `CodeBlock`, with no error.
- **A page** is a closed `html` fence, or a whole raw document on lines of its own with an empty line before it. It is
  a `StaticPage` (`web/src/conversations/StaticPage.tsx`) with the drawing's frame and controls: Preview or Code, Copy
  (the source as written), Download (the page that is shown) and Expand. It is on white in both themes, 28rem high at
  most and 12rem for a few elements, and scrolls inside, since a frame that runs nothing can't say how high it is. It
  is named by its `<title>`. While it is written it is code, in the
  same frame, so the focus stays on Copy when it ends. A line under the preview says when parts were left out. What can't
  be shown stays code.
  [What it leaves out](architecture.md) is in the architecture notes.
- **To draw a language in another way**, change `drawCode` in `ReplyMarkdown.tsx`. It gets the fence with its
  `lang`, its `text` and `closed`, which is `false` while the closing fence is missing.
- **A quote that starts with** `[!NOTE]`, `[!TIP]`, `[!IMPORTANT]`, `[!WARNING]` or `[!CAUTION]` is a
  `Notice` that isn't announced on its own.
- **What is wider than its place** scrolls in a `ScrollRegion`, which takes a name and a tab stop only
  while it overflows. Code reads left to right in every language.

### The gallery

Run `node --test web/e2e/gallery.e2e.mjs` from the repository root with Playwright Chromium
installed. This separate check starts the development gallery on loopback, measures each
section at six widths from 320px through 3440px, and closes the server. It checks English in
light mode and Brazilian Portuguese in dark mode with right-to-left layout. It also checks
44px touch targets on segmented controls and wrapping of unbroken values.

`pnpm --filter @taskto/web run dev`, then `/_gallery` on the dev server: the colour
and type roles and every component's specimens, with switches for light and dark, the sample second
brand and the direction. It collects every `<Name>.gallery.tsx` beside the components
(`import.meta.glob`), so a new component adds its own file. It exists on the dev server only:
`main.tsx` opens it under `import.meta.env.DEV`, so a production build has none of its code. The
query `?theme=dark&brand=harbor&dir=rtl` sets the switches, for captures. Its text goes through
`t()` like every screen's (`gallery.*` in the locale files), so the gallery can be seen in each
language.

## The layout rule

A `Page` (`web/src/ui/Page.tsx`) fills the pane and owns its vertical scroll. Choose a
layout when the screen can share the same measure for its header, navigation and body.

- `layout="form"` centres a focused task or form at up to `--width-reading` (760px).
- `layout="collection"` centres a directory or list at up to `--width-list` (1,040px).
  Home uses it too: its message box and its cards share that width ([Home](#home)).
  Apps, templates and launched apps share this measure. At 84rem of available content width, four apps
  in a group or three shared spaces can use two columns and expand to 2,080px.
  The audit log gives its filters and table up to 1,272px. Everything else in settings follows
  [A settings page](#a-settings-page).
  In connected files, selecting a file puts its preview next to the list at 70rem of available
  width. The list takes two fifths of the space and the preview takes the rest, up to 1,832px
  in total. In smaller panes the preview follows the list. Closing it refocuses the file.
- `layout="workspace"` uses the pane's width with shared gutters. Fields
  and copy controls keep the reading measure, and prose wraps at about 70 characters.
  Tables, canvases and other wide content can use the available space. A plain `Page`
  gives screens such as boards and document editors room for their own layout and scrolling.
  When the Files & Docs editor has at least 1,120px it offers **Side by side** alongside **Write**
  and **Preview**. Each side takes up to 760px. Narrowing the pane hides the live preview
  and leaves the same text area in place. Widening the pane restores the preview.

The shared gutters follow the pane, so a narrow split on an ultrawide screen gets phone-sized
gutters. Keep secondary work after primary work in the DOM. Use `.ui-page-split` for two blocks
that each fit at about 22rem. It uses the nearest inline-size container, places the blocks
side by side from 46rem, and uses one column when only one block is present. Omit absent
or restricted blocks from the layout. Keep both blocks in the page's
scroll flow. A board's columns, a desk's independent panes and a conversation's transcript
and composer have their own scroll arrangements.

- **One header.** Use `PageHeader` for the page’s single `h1`. The path comes first.
  The title and its actions share a line, with the action group centred vertically against
  the title. The group wraps together below the title when space runs out. Help follows
  the actions in reading and keyboard order. A list beside a detail view has a
  `PaneHead` ([list panes](#list-panes)). When the list becomes the page, give it the page heading.
- **Compare siblings at the same pane width.** Align the heading, navigation and body at
  the same inline start. A shorter form inside a collection keeps that start. Compare
  empty, populated, loading and failed states with the same gutters. Check both directions
  in a narrow pane on a wide desk. `web/e2e/app/shared-layout.e2e.mjs` compares Inbox,
  Templates and the builder with different amounts of help and navigation.
- **Keep controls together.** Let row actions and statuses wrap within the row. Use
  `actionsBelow` when a group needs its own line at every width. Keep long labels readable
  in fields, notices, badges and empty states. Give a wide table its own scrolling region.
- **One empty state per task.** If a filter has no results, explain that once in the
  visible pane. Offer the action that gets the person unstuck. Only ask them to pick a
  result when there is a result to pick.
- **A page gets one short line of help at most.** The line under a title is one sentence of about
  160 characters or fewer; a page or a panel never opens with a paragraph about itself. What explains
  a first use is in the empty state, what explains a control is beside the control (its hint, a
  menu item's description, or a note that shows only when the control is in the state it explains),
  and a rule an admin must know before approving, such as what an app reads or asks of an outside
  service, is a short lead and a list. Text that has to stay long is an error that says what
  happened and what to do, a confirmation that lists what is lost, a consent text that lists what is
  shared or approved, or a prompt sent to the agent, and each says so where it is written.
- **A conversation's head is one line** (`ConversationHead`): the title, which is the button that
  renames it in place (a pencil shows on hover and on focus, and always where there is no hover;
  Enter on the focused title edits, Escape cancels, an emptied or unchanged name leaves the old
  one and sends nothing), chips for the model and, for an app's or a routine's conversation, where it came from
  (hidden when the head is narrower than 40rem, whatever the window), a status badge only while the
  stream is not live (a polite live region says each change, the return to live included), and icons for
  share and voice with Rename, Archive and the rest in the more menu. The conversation has no space of
  its own, so there is no space chip.
- **One primary button per screen.** The thing the screen asks you to do is `variant="primary"`;
  everything else is a plain button, a ghost button, or, past three actions on one object, a
  `MoreMenu`. In a dialog the actions are [at its foot](#a-dialogs-foot), the primary last; in a form on the page they
  follow its fields, the primary first (`FormActions` in settings).
- **A text button on an edge lines up with the content.** A ghost button's padding is empty until it
  is pointed at, so at the start or the end of a line its text looks indented. Give it
  `edge="start"` (a back link above a title, "Blocked" under a card), `edge="end"` (the last
  action of a header) or `edge="both"` (a header action that wraps to a line of its own on a
  phone): the text meets the edge and the hover and focus shape reaches 9px past it, inside the
  page's gutter. The chevrons of `back`, `chevron-start` and `chevron-end` have empty sides in their grid, which the
  button takes off too. It works for `variant="ghost"` only, keeps the 44px target on touch and follows the
  reading direction. A screen writes no negative margin for this. The shape is painted
  outside the button's box, so it never makes what holds the button wider or gives it a sideways scroll.
- **A menu's labels line up, and what deletes is last.** When any item of a `Menu` has an icon, the
  items without one leave its room (`Menu.css`), so a screen adds no spacer. Two items of one menu
  don't share an icon: "Copy path" is `copy` and "Copy document link" is `link`. An item that
  deletes or removes is `tone="danger"`, the last action, after a `MenuSeparator`.
- **An icon keeps one meaning.** `download` is a download and `restart` reads something again; a
  chevron only opens, closes or moves one step, and `clock` is time or history. A whiteboard is
  `whiteboard` wherever it is named, and a note is `sticky`. `read` (two ticks) and `unread` (a ring
  with a dot) mark something read or unread; `check` completes, chooses or turns on. `bold`, `italic`,
  `heading`, `list`, `checklist`, `quote`, `code` and `table` format a document; `text` is a piece of text on
  a whiteboard and `rows` a list of things.
- **States.** Loading is a `Skeleton` of what is coming, with "Loading" said to a screen reader;
  empty is an `EmptyState` that says what to do next, with the action; an error is a `Notice` with
  `tone="danger"` (an alert) that says what failed and what to do, from the server's code
  (`errorText`). Something off or unavailable is `tone="neutral"`, not the success colour.
- **A dashed outline means "drop something here", and nothing else.** An empty state has no outline:
  its title in the section style, a line of text and its action sit on the page's own background,
  aligned to the inline start like the content they stand in for, which is what tells it from a
  skeleton (grey shapes) and from a notice (a coloured panel with a tone). The message box, My files,
  the profile picture editor, a `FileDrop`, board columns and app kanban columns show a dashed outline
  only while something is dragged over them. `web/src/ui/dashedRule.test.ts` checks this list.
  Inside a board's column a card being dragged also shows where it will
  land: a two-pixel line of the accent edge colour above the card it goes before, or below the last
  card, that follows the pointer (above or below the middle of the card under it), is hidden when the
  drop would change nothing, and goes with Escape or the end of the drag; the keyboard and touch way
  is the card's Move menu, which needs no mark. A warning, a note or something unavailable uses a
  solid border, a tone or a sunken background.
- **A card is a thing, and a section is not.** A surface with an edge and a radius is for what can
  be picked up, opened or moved as a unit: a board card, an app in the list, a card on Home. The
  sections of a page are a heading and space, so a form, a value or a block of text sits on the
  page's own background under its `Heading` (`<Panel plain>`, which draws no edge). A list of rows
  or a table keeps one `Panel` with an edge around it, its rows told apart by hairlines. That edge
  has no padding, so rows and tables reach it; an `EmptyState` directly in it is inset by itself, and
  the few panels that hold text or a form are `<Panel padded>` (rows at the end of one reach its edges
  under a hairline). Never put
  a surface with an edge inside another: a `Panel` inside a framed `Panel` draws no edge (and
  says so in development), an app on its page has no frame of its own, and the tiles an app asks for
  (a stat, a chart) are plain inside a card of the app and inside a Home widget. The exceptions are
  a dialog's content, a board card in a column and the app's own cards on the page. A control
  (a field, a button) is not a surface in this sense.
- **Lists** are `Rows` of `Row` (a title, a line of detail, a status badge, the actions) in a
  `Panel`; a table of many columns is `Table`, whose column with a `hiddenHeader` is the row's actions
  and sits at the end of the row.
  A conversation's row keeps no standing button: its owner's Rename is the item of the row's menu
  ("More actions for <title>", the item named "Rename <title>"), so the title takes the width a
  button would; a row of a conversation shared with you has no menu.
- **A settings form has one rhythm:** `--space-2` inside a field, `--space-4` between the parts of a
  form or a padded panel, `--space-3` under a section's heading and between a field and the button
  beside it, whose bottoms line up. A field takes no room for an error it doesn't have, and a button
  keeps its own width.
- **A button beside a field lines up with its input**, also when the field has a hint or an error under
  it. On a phone the field then takes a line of its own and the button goes below it.
- **On a phone a settings page says what it is for before its buttons**, a table of people leaves out
  the avatars, and a list of a name, a state and one button is `Rows`, not a `Table`. An email address
  is written with `Email`, which lets it break before its `@`.
- **A board's header says its name once.** The name is the title, with the switch for other boards and
  spaces beside it. The switch shows the space's name where it differs from a personal board's own. The
  actions end where the columns end, the primary last, and keep their place while the board loads
  (`web/e2e/app/board-header.e2e.mjs`).
- **A card on a board tells its facts in one order:** the title, when it is due and that it is blocked, why
  it is blocked, its labels, and who has it at the end. A date less than half a year away leaves out its year. Overdue is `danger`, today and tomorrow are
  `warning`, and blocked is a `neutral` badge with its icon and word, so what is late stands out first.
  The card's own surface never changes with its state.
- **An open card's fields are one list,** each label beside its value and all values on one edge. A field
  says a fact once: the date is in the field and the badge beside it says only "Overdue". What can be
  added is the list's last row.
- **An open card** is a `Drawer` over its board, not modal: the board stays usable beside it. On a
  wide window the columns keep the width they have with the card closed and lie under it; the
  board's head (Add a card, the filters) stays clear of it; the columns' sideways scroll brings the
  last one out from under it; the open card's tile, and a tile that takes the keyboard, are scrolled
  beside it. Up to 1,024px the drawer takes the screen.

### List panes

Conversations, Files & Docs and Routines each keep a list beside what it opens. The three are one
design, so moving between them changes the content and nothing else.

- **The header is `PaneHead`, in this order.** One row: the title (`--type-pane`), search, the main
  action ("New", with its full name for a screen reader where the word alone is not enough), a "…"
  menu with what is used less, and the control that hides the list, always last. Then the filter.
  Then the ways to another place, each a `PaneLink`: Routines under the chats, My files and the
  connected sources under the files, and the way back. In Conversations, **Select conversations** and
  **Trash** are in the menu. Routines is not: a feature people have to find stays in view. A title
  too long for its row wraps between words beside the actions, at either size; only in a pane too
  narrow for its longest word and the actions do these take the row below, as one group. Where the
  list is the whole page the title takes the page's size, until the header is narrower than 352px.
- **One edge.** The title, the filter, the section labels and the rows' text start 16px from the
  pane's edge, and the "…" of the header and of every row end on one line. A row's ground reaches 8px
  further on both sides. In a tree the arrow or the icon of the first level is on that edge. A mark
  (unread, running) follows the title, so it never moves the text.
- **One row.** `<Rows pane>` for a title with a line of detail, `ui-pane-row` for a single line (the
  tree, a `PaneLink`); both are in `Rows.css`. They have a medium radius, 8px of padding, the `ui` type
  (`ui-strong` on the current row) and no rule between them: the space is the division. A title is one
  line, cut with an ellipsis.
- **Green is for the main action and the selected row.** Everything else in a pane is neutral: the
  unread dot, the running plane, links in a row. A badge that asks for something keeps its tone.
- **One width.** 320px, less when the page is narrow. The chats' pane can be dragged wider or narrower.
  The files' pane gives way first: it takes 320px only when 50rem is left beside it, since a document
  narrower than 720px opens without the visual editor and a whiteboard narrower than 730px gets
  Excalidraw's phone toolbar.

`web/e2e/app/list-panes.e2e.mjs` measures the three in both languages at 1440px and the touch targets on a phone.

## Home

Home (`web/src/home/`) is a greeting, the message box and a grid of cards, in that order.

- **One title.** The page's `h1` greets the person by first name for the time of day
  (`greeting.tsx`), and the date is the one line under it. The tab, the sidebar and the window keep
  the name Home. The message box has its own heading, for screen readers only. In a pane under
  28rem, Customize shows its icon alone and keeps its name.
- **The message box comes next.** One row of pills follows it: the last chat to continue, then the
  shortcuts the person chose. Release notes and the setup checklist are cards below it.
- **What arrives late doesn't push what is there.** The row of pills keeps its height until Home's
  answer is in. An admin's cards wait, as skeletons, for the setup checklist that goes above them.
  The line that says no agent is available is under the message box, never above it, and its room
  is kept only when it is expected: the checklist says no AI service is connected, or the last
  answer in this session said so. Room is never kept for something that is usually not there.
- **One style of card.** `HomeCard` and the widgets share `.ui-home-card`: a `Panel` with a small
  muted heading, at most one quiet link at the end of its line, then plain rows with the detail at
  the end in muted type. Rows have no hairlines, a title that doesn't fit ends in an ellipsis, and
  the full one is the link's name. Cards in a row have the same height, and every gap is `--space-4`.
- **Green is for the main action.** The send button and the checklist's next step are the only
  green that Home draws. Its meter, marks and links are neutral. What an app draws inside its
  widget is the app's own.
- **Nothing empty is large.** A card with nothing to show says so in one muted line. That holds
  for Recent files when the person placed it. While Home chooses, it is left out without files.
- **Recent files are three files to reopen**, across the spaces the person can read, by when each last
  changed or was last opened in this browser. A shared space's name is beside the date. While Home
  chooses, this card and the recent chats wait for each other, so neither resizes the other.
- **Needs you is the first card, for everyone.** It lists what waits for the person across the
  workspace ([api.md](api.md#what-waits-for-you)): what expires first, then what waited longest. A row
  has an icon, the title, what it asks and when it expires or began, and opens the place where the
  answer is given; nothing is answered in the list. It can't be removed, and with nothing waiting it
  isn't drawn. What couldn't be checked is named there, so a list with a gap never looks empty.
- **Working now is the person's running chats**, in a card after it, without those that Needs you
  already lists. One that waits for the person and isn't listed there yet comes first. It isn't drawn
  when nothing runs. Both cards show five rows and a Show all button.
- **No agent is working** is one muted line in Resume work. It shows only when the server has answered
  for every chat and the person has an agent to use.
- **The number beside Conversations in the sidebar is the number of rows in Needs you.** The bell keeps
  counting unread notices. Both lists are read again every 30 seconds while the page is visible, when it
  comes back into view and after an answer given in the app.
- **Until a person arranges it, Home chooses.** With nothing placed it lists the recent chats and files,
  or a few starting points when there are no chats. The first built-in item or widget a person places turns
  that off, and from then on Home shows only what was placed.

## The rules of the interface review

The rules the interface was reviewed against, so the next screen follows them and a reviewer can
point at one. Each is a sentence or two with an example from the app. Where a rule has its own
paragraph above or below, this section only names it; where a test keeps it, the test is named, and
a rule with no test is kept by review. The words (names, wording, tone, the two languages) are in
[i18n.md](i18n.md#the-words).

### The page

- **The work comes first.** A page starts with its content, and chrome that only repeats the page's
  title is not drawn. The desk's name row and tab strip appear with the second tab ([the desk's own
  rows](#the-desk)), Home opens with a greeting and the message box, a starter app opens with its content and not with
  its own name and icon again, and a published document shows its title once.
- **One short line of help per page at most.** What explains a first use is in the empty state, what
  explains a control is on the control or behind its [info button](#explanations-and-state-marks), and what must stay long sits behind a disclosure: a
  conversation's Share dialog keeps its conditions behind "What they see", attaching a file adds one
  short line to the message box, the Files & Docs note about agents is the description of the "Hide
  from agents" item, and an app's schedules, offline use and history are in "About this app"
  ([the layout rule](#the-layout-rule), [About this app](#under-an-app-about-this-app)).
- **Desktop does not show everything because there is room.** A header has one primary action, the
  rare ones are in its "…" menu, and on a desktop window a header stays on one line (on a phone, or
  in a narrow pane, its actions go under the title). If the phone's layout folds something,
  the desktop's usually should: the board has one Filter button at every width, an app's page has
  "Edit with AI" and a More actions menu, a conversation's Rename is an item of its row's menu, and
  Settings folds its menu into the picker whenever its page would get under 640px.
- **A button says what happens, an empty state invites the first action, an error says what to
  do.** "Answer again", "Add a card", "Publish", never "OK" or "Submit". The empty conversation list
  is the message box, ready to type in; a failure says what failed and what to do next, and a
  message about something that changed under a person says since when ([States](#the-layout-rule)).
- **A card is a thing, and a section is not**, and **details are separate items, never a line joined
  by dots**: both are rules of their own above ([The layout rule](#the-layout-rule),
  [Components](#components)). One style of group label, in sentence case, belongs with them.
- **Shortcut hints only where a keyboard is likely**
  ([Keyboard hints](#keyboard-hints); `web/src/ui/keyboardHint.test.ts` checks the hiding rule and
  the elements that carry it).
- **Three entries for settings, and no more.** Settings is the person's own, Workspace admin is the
  workspace's and Server admin is the server's, each shown by role, each with its own menu: they are
  not one entry with three parts. A page has the name its menu item has.

### The identity's two marks

The ink line and the hard lift, both in `rule`, mark the message box, the place where the person
talks to the agent, and nothing else is drawn that way. The current item is soft leaf
(`accent-soft`): the sidebar's current page, the rail's, the drawer's, the settings menu's and the
current row of a list or a tree, with a
destination that holds several pages marked while one of its pages is open; a tab keeps its ink
underline. Everything else is a plain surface with a hairline.

### The message box

The box of a chat (`web/src/conversations/Composer.tsx`) is the same in a new chat, an existing one, a
desk pane and the app builder.

- **Send stays above the on-screen keyboard.** While the keyboard is open the lines of controls are in
  reverse: the tools and Send directly below the text, then the choices, then any attached files
  (`web/e2e/app/message-box.e2e.mjs`).
- **Green means the main action or the selected item, and nothing else.** That is Send while there is
  something to send, and the check (`accent-edge`, at least 3:1 on the menu) or the soft fill of what
  is chosen in a menu. The box, its lift, its focus ring (`border-strong`), the icons, the context ring
  and the name of a mentioned agent are neutral (`web/src/conversations/messageBox.test.ts`).
- **The controls are one row on one baseline**, in line with the text above them: who answers (the
  agent, then the account), a hairline, how (the model, the effort, the permission), and at the end the
  tools and Send. A row that is too narrow wraps whole controls, and what the person has to read (why a
  model has no tools, an error) stands above them. The built-in Assistant's name folds first, then every
  agent's (`web/e2e/app/message-box.e2e.mjs`).
- **A choice is an icon, a short label and a small quiet arrow.** The short label is the part that
  tells one choice from another ("Work", "Opus 5.6"); the whole name is the control's accessible name,
  its tooltip and its line in the menu (`MenuButton`'s `mark` and `full`).
- **An icon says what kind of thing it is, not whose.** The agent is the paper plane drawn for small
  sizes (`agent` in `Icon`), or the icon its maker chose; the bubble means conversations. An account is
  a person, a coding agent a terminal, a model a sparkle, a person's computer a computer
  (`web/src/conversations/ToolbarMark.tsx`, `web/src/agentProfiles.test.ts`). The one exception is the
  logo of a coding agent's or a model service's maker, below.
- **The permission explains itself in its menu**, one sentence beside each choice, and the chip
  carries the sentence of the current one as its description. "Acts without asking" is amber with a
  shield and an exclamation mark, always with its words and never cut, and stays in view on every size.
  A reason the person can't change, such as a coding agent that only runs that way, stays on the box.
- **Send is an arrow up**, filled when there is something to send and a quiet outline when not.
- **Dictation covers the box, never the page** (`web/src/conversations/DictationPanel.tsx`), from the press
  of the microphone to the text, so the conversation stays readable. One panel changes in place through
  three states that differ in words, colour and picture: *Starting the microphone…* with a grey microphone,
  never "listening" before it is; *Listening* with a red one, the clock and the level; *Turning speech into
  text…* with the small paper plane. The box keeps its height from one to the next. **Turn into text** is
  the one green thing, and Cancel is in the same place in all three.
  - The box under it is `inert`, so Tab can't reach it and nothing in it can be sent. Focus is on the
    panel: Enter finishes the recording and Escape cancels. The line above the box gives the keys that work
    in that state in place of its usual ones: Enter only while listening, Escape in all three. When the
    panel closes, the focus is back in the text.
  - A state is announced once, by a status region outside the panel, and *Listening* is announced with what
    Enter does. The panel's own description is "Esc cancels." in every state, because a screen reader may
    read a description again when it changes under the focus. The clock and the level are silent.
  - The level (`VoiceLevelBars.tsx`) is the microphone's own signal: dots in silence, bars that move along
    with speech. It is drawn outside React's state, so the box isn't drawn again for each frame. With reduced
    motion the bars stay where they are and fill from the start as the voice gets louder, and the plane is
    still.

### Logos and colours of providers

A coding agent or a model service is shown with its maker's logo where the app knows for certain whose
it is, through one component, `ProviderMark` (and `AgentMark` and `AgentName` for a coding agent), in
`web/src/ui/providerMarks/`. Anything else keeps its icon: a terminal for a coding agent, a server or a
sparkle for a model service.

- **What counts as certain.** A coding agent is known by its CLI's name (`claude`, `codex`, `opencode`,
  `grok`, `antigravity`), also with a shared account or on a person's computer. Each of them has a logo
  today; one added without a logo shows the terminal, and a test asks for that choice. A model service is
  known by its address, only over `https` and only at its maker's own host (`api.openai.com`,
  `api.anthropic.com`). An OpenAI-compatible address is not OpenAI, and a model's or an account's name
  proves nothing. The chat's menu isn't told a service's address, so a service keeps the sparkle there. A
  coding agent that runs several makers' models keeps its own logo. taskto's own agent is the paper plane.
- **The files are the owners'.** They are unmodified, with their own light and dark versions where there
  are any, and are served by the app itself. The one exception is Grok's: an embedded HTML element that
  draws nothing was taken out, because a logo's file may only draw shapes, and it looks the same without
  it. Never redraw, recolour, crop or stretch one, or take it from a third party. The slot is the size of
  an icon (16 or 20 px); the Blossom's image is larger than the slot because its clear space is part of the
  file, and OpenCode's is never under 16 by 20 px. At least 8 px stand between a logo and its name, and
  the name stays on the baseline of its line. The logo is hidden from screen readers, since the name is
  beside it. Where there is no room for that (a badge, a list's small print, a sentence, a `<select>`), the
  name stands alone.
- **They belong to their owners** and are not under the repository's licence. They identify a product and
  imply no endorsement. `web/licenses/provider-marks.txt` says so, with where each file came from and its
  owner's rules, and the build puts it in `/assets/THIRD_PARTY_NOTICES.txt`. A new logo is added there,
  after reading its owner's rules.
- **To remove a logo**, delete its `.svg` files from `web/src/ui/providerMarks/`: every place falls back to
  its icon, with no other change to the app. Then take its lines out of `provider-marks.txt` and its
  entries out of `providers.ts` and the tests. With no `.svg` left, the notice is left out too.
- **A provider's colour** marks its section in a menu (`MenuSection`): a thin edge at the inline start and
  the name, never the logo. `ProviderMark.css` gives each coding agent one role as `--provider-color`:
  amber for Claude Code, violet for Codex, sky for OpenCode, pink for Grok Build, blue for Antigravity. Any
  other provider, and a person's computer, is neutral. None is green or teal, which would read as
  selected, and the name always says what the colour does.
- **A section** has a divider only between it and the one before. What every provider of a kind has in
  common is said once, before the first of them, and describes each of their models; what is true of one
  provider stays in its section (`web/src/conversations/modelSections.test.tsx`).

### A page holds still

- **While it loads.** Loading draws the shape of what is coming, and what the shell has already
  drawn does not move when the rest arrives: the desk switcher's row is there from the first frame,
  so the sidebar's items stay where they were drawn, and the layout shift of a slow page stays under
  0.1 (`web/e2e/app/loading-shift.e2e.mjs`).
- **While a reply streams.** The message box is the same height at rest and while the agent works,
  the end of a reply adds nothing above what is being read, and a reader who scrolled up is not
  pulled down: a "New text below" button says the reply went on and takes them back
  (`web/e2e/app/conversation-steady.e2e.mjs`).
- **While choosing a mention.** On Home and in a conversation, typing `@` opens a list below
  the message box when there is room and above it when space is tight. Long lists
  scroll inside the menu. The text field and Send stay in place, and focus stays in the field
  (`web/e2e/app/conversation-steady.e2e.mjs`).
- **Going offline is shown once.** In the shell, one line sits at the top of the column beside the
  sidebar, directly above the page (under the app bar on a phone), says that changes can't be
  saved, and goes when the connection returns. The sidebar doesn't move, a form keeps what was typed
  and its error goes with the line, and a desk layout that can't be saved raises no toast
  (`web/e2e/app/offline-line.e2e.mjs`).

- **A lost connection takes no room.** When a chat's stream drops for more than 2.5 seconds, one line
  on the lower edge of its header says "Reconnecting… Nothing is lost.", and "The agent keeps
  working." where the chat is wider than 36rem. It is the only place that says so, it is announced
  once, and it lies over the page, so the transcript keeps its height and its place when the line
  comes and goes. With the keyboard open in a short window the header is hidden and the line is at
  the top of the chat (`web/e2e/app/connection-lost.e2e.mjs`).

### States read as what they are

A failure that is final is `danger`, an alert. What is only under way or was chosen is not: a retry
in progress is a `warning` notice that says "Trying again…" and is a status, not an alert, a reply
the person stopped is a quiet line and not a notice, and speech that wasn't heard is a quiet `info`
notice, not `danger`. An object's state is a [status label](#status-labels). A step that failed shows its mark and the word
([an agent's steps](#an-agents-steps)); several attempts at one failure are one notice with the count;
an attempt that succeeds after failing shows no failure at all (`web/src/conversations/liveStates.test.tsx` checks the tool, the retries and the
stopped reply). The action under a good reply is **Answer again**, and under a failed or a stopped
one **Try again** (`liveStates.test.tsx`, `web/src/conversations/turnFooter.test.tsx`).

### One disclosure

What opens and closes in place is a `Disclosure` (`web/src/ui/Disclosure.tsx`), so it looks and works
the same everywhere. The whole line is one button: an icon, the summary, what it ends with (a state, a
count), and a chevron at the end that turns over when it is open. There is no "Details" pill and no
second target. `look="line"` is a row as wide as its place; `look="text"` is a small text control, such
as "Details" in a request for permission.

- The button has `aria-expanded`, and `aria-controls` while it is open. What is closed is not in the
  page, so it isn't read, tabbed to or found. Enter and Space work, and the focus stays on the line.
- A link or a button that belongs to the line is its `action`, beside the button and never inside it.
- One that opens by itself (`opensByItself`) follows its reason until the person opens or closes it;
  then their choice stays.
- Its hover and focus shape is painted 8px outside its box, like a button's `edge`, so the icon and the
  chevron meet the content's edges and nothing that holds it gets wider.
- It is 44px high on a touch screen, and with reduced motion the chevron doesn't turn slowly.
- **Nothing a person must see is only inside one:** not an error, not a question, not what is being
  approved.

`web/src/ui/Disclosure.test.tsx` checks these. `DisclosureButton` and `useDisclosure` are its parts, for
a list whose lines are not a plain body (the group of an agent's steps).

### A dialog's foot

Every dialog is a `Dialog` or a `ConfirmDialog` (`web/src/ui/Dialog.tsx`), and its actions are always in
the same place. A dialog never lays out a row of buttons of its own.

- **The actions are together at the inline end, and the main one is last**: what leaves everything as it
  is, then what the dialog is for. There is one main action, `primary` or `danger`.
- **Why the main action can't be used yet, or what it will do, is the `hint`**: at the inline start, on
  the centre line of the buttons, and above them when the two don't fit. It is a polite live region and
  describes the main action by itself, so a screen reader says it with the button. Give `null` while there
  is nothing to say and the region stays. An error is not a hint: it is a `Notice` in the content.
- **On a phone the reading order takes the whole width**: the hint, then the actions sharing the line.
  They are 44px high on a touch screen.
- **Content that holds its own actions**, such as a form that is also drawn on a page, gives them with
  `DialogActions`, which draws them at the foot of the dialog it is in.
- **One inset and one scrolling area.** The title, the content and the foot start at the same place, and
  the close mark ends where the buttons do, on the title's first line. Only the content scrolls, so a list
  in it has no height of its own. A thin line shows under the title or over the foot only while content is
  cut off there (`useCutOff`).
- What opens in a dialog is a [`Disclosure`](#one-disclosure), never a `<details>` with the browser's
  triangle.

`web/src/ui/Dialog.test.tsx` checks the order, the description and `DialogActions`, and
`web/e2e/app/dialogs-and-labels.e2e.mjs` measures the rest from 1440 to 320 pixels, in light and dark.

### Status labels

The state of an object (an app, a person, an invitation, a request, a connection) is a `Badge`
(`web/src/ui/Badge.tsx`), the same everywhere: a word with a mark, never colour alone.

| Tone | Mark | For |
|---|---|---|
| `neutral` | none, or the `icon` given | a state that asks for nothing: a draft, unpublished changes, paused, off, ended |
| `success` | a check | what works: live, connected, approved |
| `info` | a clock | what is under way or waits for someone: starting, requested, invited |
| `warning` | an alert | what needs a person soon, and still works |
| `danger` | a block | what failed or is stopped |

- **A healthy state is quiet.** `success` is the neutral ground with only its check in green, so a list
  where all is well doesn't shine.
- **A draft is not a warning.** It is where every app starts.
- An `icon` replaces the tone's mark when one says more: the pencil of a draft, the lock of a folder.
- In a list the labels start at one place, apart from the buttons. Where the row is narrow the label goes
  under the name and starts with it.
- **A count and a selection are not states**: a count is text or the sidebar's count, and the chosen item
  has the selected ground.

`web/src/ui/marks.test.tsx` and `web/e2e/app/dialogs-and-labels.e2e.mjs` check them.

### An agent's steps

What an agent did is quieter than what it says. Each step is one line (`ToolLine.tsx`): an icon for the
kind of thing it was, what was done in plain words, its target, and its state at the end when there is
something to say. The line opens the details.

- **A target is cut, never lost.** A file's path gives up its folder first and keeps the file's name;
  other text is cut at the end. The whole of it is the line's title, what a screen reader reads, and in
  the details.
- **A state is a mark and a word, never colour alone:** running (a spinner), waiting for you (a clock),
  didn't work (an alert) and refused (a block). A step that worked says nothing more.
- **Steps in a row are one group** from the second step on, also when they came in several replies with
  no words between them (`stepRuns.ts`). While it works the group's line names the current step, and when
  the turn is over it says how many tools were used, at the same height, so the page doesn't move.
- **A failed step stays in view** under its group's closed line. So do an app, a proposal and a request
  for help, which are never in a group.
- **What a reader may not see stays withheld and says so.** A private step is a line of its own with a
  lock and nothing to open, and a reader of a shared conversation is shown what was done and not its
  target.
- **A question is not a step.** A request for permission is always open above the message box, with the
  command, the target or the whole input in view before the buttons. Only what repeats it is behind
  Details.
- Opening a line keeps it where it is, also at the end of the transcript, where new text is followed.

`web/src/conversations/toolFolds.test.tsx`, `liveStates.test.tsx`, `stepRuns.test.ts`,
`CliPermissions.test.tsx` and `web/e2e/app/conversation-steady.e2e.mjs` check them.

### Explanations and state marks

- **A row shows its name, its value, its state and its action.** What explains it goes behind one
  `InfoTip` right after the name: an info button named for its subject (`common.aboutNamed`, "About
  CLI workers"). What applies to the whole page goes in one beside the title (`PageHeader`'s
  `titleAction`), and what applies to a section beside the section's title (`Section`'s). Server
  admin's settings are the example (`web/src/settings/ServerTab.tsx`); in the settings, `AboutTip`
  (`web/src/settings/parts.tsx`) is an `InfoTip` named that way
  (`web/src/settings/infoButtons.test.tsx`).
- **The one line under a title stays in view**: it says what the page or section is for. What a figure
  means goes behind the info button; why a figure is missing doesn't.
- **A disclosure is for content, not for explaining**: a skill's instructions, what an export leaves
  out, how to recover a password, setup steps, filters. New ones are the
  [`Disclosure`](#one-disclosure) component, and `MoreAbout` is one with the settings' text. On a
  settings page a [`Fold`](#a-settings-page) keeps what is closed in the page; never in a dialog.
- **A property with no value keeps its row where the absence says something**: a computer that serves no
  workspace, a routine that never ran, an empty field of an app's record. Only an optional property
  that a person adds, as on a card, takes no row until it has a value.
- **`InfoTip` is a disclosure, not a tooltip.** It takes a `label`, its content and a `size`. Click, tap,
  Enter or Space toggles it, and resting the mouse on it opens it. It stays while the pointer or the
  focus is in the button or the panel, so it can hold links and copy buttons, and closes on Escape,
  which gives the focus back to the button, or on a press outside. One is open at a time, and a hover
  never replaces one in use. A click on one the hover opened keeps it open (`web/src/ui/InfoTip.test.tsx`).
  `Tooltip` stays for a short name or hint: it ignores touch and can't hold a control.
- **A lasting state is a `StateMark`**: an icon with a name, never colour alone. A touch screen has no
  tooltip and a mark is not a tab stop, so the row's info panel names its marks in words. In the
  settings, `lock` means that the value is fixed where the server is started; a restart is said
  [in words](#a-settings-page).
- **Never behind an info button:** an error, a warning, a change that waits for a restart, why a saved
  value is ignored, "Not installed" and how to fix it, the words of a consent, and a list of what is
  shared, approved or lost (`web/src/settings/server.test.tsx`, `web/src/settings/movedHelp.test.tsx`).

### The document editor

Reading a document and editing it are the same page, so pressing Edit changes what a person can do and
not how the text looks (`web/src/knowledge/`).

- **One set of rules for the text.** Reading, Visual and Preview all take their type, spacing, lists,
  quotes, code and tables from `prose.css`. The visual editor draws its blocks with the same
  `ui-prose-*` classes (`readingLook.ts`), so a rule is written once. What reading does and the editor's own
  elements can't (a column of numbers set to the end, a line break in the source shown as a space) is drawn
  by decorations, which never reach the saved Markdown. A new kind of block gets its class there.
- **A heading looks as it reads.** The page's title is the `h1`, so reading draws a document's `#` one step
  down. Visual keeps the document's own levels in its markup and takes reading's sizes.
- **Spaces stay plain spaces.** Where reading sets `nowrap`, Visual sets `pre`: where text
  collapses its spaces, a browser puts a no-break space in for one typed at the end.
- **One edge.** A field has one border (`border-strong`), and its focus ring is drawn over it, inside the
  field. It never makes a second line.
- **The toolbar is icons of one size in groups** (`web/src/textEditing/EditorToolbar.tsx`), with a quiet
  `border` line between the groups, each an `IconButton` with its name as
  the tooltip, 44px on touch. It is one tab stop, and the arrow keys move in it. In Visual a tool is pressed
  when it is on at the caret, a tint with a `border-strong` edge. Write shows the marks themselves, so nothing
  is pressed there, and a tool that only inserts (a table, an image) never is. A row that is too narrow scrolls in
  itself and fades where there is more. A tool that can't work at the caret, such as Link in a code block, is
  muted and keeps its place.
- **An app's Markdown field has the same toolbar.** Write and the field (`web/src/apps/MarkdownInput.tsx`)
  take their tools, order, names and shortcuts from `web/src/textEditing/sourceTools.ts`. The label is above
  the toolbar, so the tools are next to the text they change.
- **A link is made in the link box** (`web/src/textEditing/LinkBox.tsx`), never in the browser's own prompt. It
  opens under the text it is for, which stays tinted, and above it where there is no room, inside the part of
  a phone's screen the keyboard leaves free. It asks for the address, and for the text when none is selected;
  on a link it holds the address, and a quiet **Remove link** is at the start of its foot. Enter saves, and
  Escape, Cancel or a press outside changes nothing. Saving, removing and Escape give the focus and the selection
  back to the text. An address the editor doesn't accept is refused with a line at the field.
- **On a phone the page is the only thing that scrolls.** The field grows with its text, the toolbar
  stays at the top and Save and Cancel at the bottom, edge to edge, with nothing showing under them. Both
  say how much room they take in the page's `scroll-padding` (`editorBars.ts`), so the line being typed is
  always between them. In a pane lower than 28rem, such as with the keyboard open on a small phone, Save and
  Cancel follow the text instead.

`web/e2e/app/document-editor.e2e.mjs` measures these in Chromium, and `web/src/knowledge/editor.test.tsx`
checks the toolbar and the link box.

### Dragging

A dashed outline is a place to drop something ([the layout rule](#the-layout-rule)). Whatever is
dragged shows where it will land: a board card's line between two cards, and a tab's drop zone on
the desk, a mix of theme roles with a solid edge that is `danger` when the drop is refused and lets
the page show through (`web/src/boards/dropCues.test.ts`). Files & Docs accepts dropped files in a
space the person can write, with the dashed outline while a file is over it, and in a space they can
only read shows no cue and says why on a drop (`web/src/knowledge/libraryDrop.test.tsx`). A drag is
never the only way: the card's Move menu and the tab menus do the same with a keyboard or a touch.

### Touch and motion

- **44px targets.** On a touch screen (`pointer: coarse`) every control is `--control-touch` high,
  also a disclosure's summary; a mouse keeps the smaller size
  (`web/e2e/app/touch-targets.e2e.mjs` checks the summaries; the other controls
  take the size from the components' own rules). Excalidraw's own
  buttons on a whiteboard are made that size too (`web/src/whiteboard/Whiteboard.css`).
- **A touch tablet in portrait uses the phone's drawer.** The rail has no labels and a touch screen
  has no tooltip, so its menu button opens the same drawer as the phone, with every destination in
  words ([The shell](#the-shell)).
- **Motion comes from the tokens.** A transition or an animation answers an action in
  `--duration-fast`, `-base` or `-slow` (120 to 240ms) with an `--ease-*` curve, and `css-check` fails
  on a literal duration under `web/src/ui/`. What loops is longer on purpose: the spinner and the
  skeleton's shimmer take multiples of `--duration-slow`.
- **The paper plane is how the app says "on its way".** `Spinner` is a small plane flying in circles,
  in the colour of the text around it: a busy button, a running tool, a conversation or a child at
  work, an upload. `PaperPlane` is the long flight, for a wait that has the space to itself (signing
  out, a restarting server, a voice reply). `PaperPlane landing` flies in once and stays, as the icon
  of an `EmptyState` where nothing exists yet. The compact flight fits a
  status line during a server update, computer pairing or desktop installation. It lands when an
  update is ready or the restarted desktop app has passed its health check. Keep the words beside it.
  On startup the small plane gives way to the page skeleton. Use one spinner for the active sync
  queue, and stop it when paused or offline. The agent's icon is the same plane, still. The moving plane never marks
  an error, a refusal, a search with no match or something the person can't open, and content that is
  loading stays a `Skeleton`. While a reply is on its way the chat shows `PaperPlane`, one flight of 14 times
  `--duration-slow`, beside a `ShimmerText` phrase that changes every five seconds
  (`web/src/conversations/WorkingLine.tsx`); a screen reader gets one sentence that doesn't change, and
  with reduced motion the plane, the shimmer and the phrase stay still. Whatever moves stops under `prefers-reduced-motion: reduce`, with a rule in the
  stylesheet that moves it (`web/src/boards/dropCues.test.ts` checks it for the board's drop line).

## Adding a screen

1. Build it from the components and the tokens only: no `<button>`, `<input>`, `<select>` or
   `<textarea>` of its own, no `tt-` class, no colour literal.
2. Its own layout goes in a stylesheet beside its components (`<screen>/<Name>.css`), every rule in
   `@layer screens`, classes prefixed with the screen's name or `ui-`, values from the tokens, and
   logical properties (`margin-inline-start`), so right-to-left works. Its module imports it; it is
   not added to `styles.css`.
3. A `Page` of the right width, a `PageHeader`, and the states above. Every string through `t()`.
4. Tests for what it does by keyboard and screen reader, by role and visible text.
5. Add it to `SCREENS` in `web/e2e/screens.mjs` with its ready check, and look at it at 1440, 820
   and 390px, light and dark ([Capturing the screens](#capturing-the-screens)).

A component a screen needs and the library lacks goes into `web/src/ui/`: one component per file,
its stylesheet beside it in `@layer components` with `ui-` classes and token values only, every
state designed (hover, focus, pressed, disabled, and loading or invalid where they apply), 44px
targets on a touch screen, and a `<Name>.gallery.tsx` of its variants, which the gallery picks up.

## The buttons

Buttons, fields and segmented controls share the 10px radius. Small buttons and fields use
6px corners. Keep regular controls 36px high, small controls 28px and touch targets at least 44px.

Use **one primary action** per group. In the light theme it has a leaf fill and a white label; in dark, a mint fill and a dark label.
Secondary actions use soft text on the surface with the same 1px control edge as a field.
Hover changes the fill and pressing adds the selected tint. The button stays in place and
`prefers-reduced-motion` turns off the colour transition.

## Fonts

The website's three families, each in the role the app needs:

| Family | Role in the app | Website's role |
|---|---|---|
| Inter | all text, labels, the controls: a dense interface wants its plain, even forms | running text |
| Bricolage Grotesque | page and section headings, standalone display headings, dialog and drawer titles ([The type roles](#the-type-roles)) | headlines, and the site's default sans |
| JetBrains Mono | paths, commands, ids and code, never labels or prose | eyebrows, paths, commands |

The website sets its body in Bricolage; the app doesn't, because forms, tables and long lists in a
grotesque with character cost reading speed. Bricolage speaks where the website uses it to speak:
in headings and in the brand. `--font-sans`, `--font-display` and `--font-mono` in `web/src/ui/tokens.css`
name them, each with the system's fonts behind it.

They come from the npm packages `@fontsource-variable/inter`, `@fontsource-variable/bricolage-grotesque`
and `@fontsource-variable/jetbrains-mono` (SIL Open Font License 1.1), imported in
`web/src/main.tsx` and bundled by Vite as hashed `.woff2` files in `/assets/`. Bricolage is the
weight-axis build (`wght.css`); the website adds the optical-size axis for its display sizes, which
the app has none of, and leaving it out saves about 50 kB. **Nothing is fetched from another site**,
a CDN or a font service included: a self-hosted server must not tell a third party who visits it.
The system's fonts show until the files load (`font-display: swap`) and for scripts these don't
cover (Arabic, Hebrew, CJK and others).

The files are split by script with `unicode-range`, so a person downloads only the scripts they see
(about 130 kB for Latin: the `latin` file of each of the three, and each only when its family is used).
The service worker precaches all of them, about 370 kB in all, so the app is set in its fonts
offline too.

The fonts' licence text and copyright lines go with the build, in `/assets/THIRD_PARTY_NOTICES.txt`
(`web/pwa/notices.ts`, which a test covers), as the OFL asks.

## The shell

The frame around every page is led by the sidebar (`web/src/shell/`), with no top bar on a wide
screen. From top to bottom: the logo; the workspace switcher (a menu: the current workspace with a
square avatar, the person's workspaces, and "New workspace" when the server lets them); Search,
with the command palette's shortcut; the sections (Home, Conversations, Boards, Apps, Files & Docs), the current one marked; the inbox with
its unread count; the pinned apps, in a group of their own, each with a small avatar; then, at the
foot, Settings, Workspace admin (for a workspace's admins) and Server admin (for an admin who
runs the server), then the account (avatar, name and email), whose menu has "Your account", the theme, the language,
"How to install the app" (which opens Settings → Help → Install the app) while it isn't installed, and sign out. The page owns its title: the shell never
repeats the section's name over it, not even in the phone's bar: the page's own title is the one
place the section's name appears, within its place.

**Names of places.** **Files & Docs** is the section for documents, whiteboards and files, and
**Team spaces** are the ones with members. A saved layout of tabs and panes is a **desktop**. The code,
the API and the technical docs keep their own words for them: `knowledge`, `shared` space and `desk`.
**My files** is the page of a person's own uploads and nothing else. It opens from Personal in Files &
Docs, with the connected file sources, and marks Files & Docs as the current section. A person's private
space is labelled **Personal** where it is listed with other spaces (the Files & Docs space selector and
breadcrumbs, a board's place, the Apps page's group, settings and approval views) and is "your
personal space" in a sentence; `web/src/i18n/libraryNames.test.ts` fails when an English string
calls it My files outside a short list of the uploads page's own strings.

Inside Settings, Workspace admin and Server admin, a destination that has related pages of its own
is one link in the side navigation, current on all of its pages, and its pages are a row of `Tabs`
links under the page's title; the phone's picker lists the destination once. The groups today:
Outside services (Workspace admin: Services, App requests, Service activity); AI and voice
(Settings: AI services, Coding agents, Skills, Dictation; Workspace admin: the same four and
Spoken replies; Server admin: Agents and tools, Voice); Security (Settings: Password and two-factor,
Sessions, Access tokens); Server health (Server admin: Updates and backups, Capacity). Each page keeps
its own address, so old links resolve, and the settings search and the command palette still list each
page, the search also by its group's name (`parent` in `web/src/settings/areas.ts`; `DESTINATION_LABELS`
names a group). Grouping never joins a personal, workspace and server page: the three areas keep their
own pages and permissions, and a group lives inside one area, so a row never links across areas.

The role a page offers controls by is the one in the shell's workspace list, read at sign-in. The
server's 403 stays the only guard; the shell only keeps what it offers in step with it. When `api()`
gets a 403 for a change (not a read) to a workspace-level route, one outside a space, it announces it
as the `taskto:workspace-refused` event, and the shell (`useRoleRefresh`, once, not per page) reads
`/api/me` again and takes the answer, so a person demoted while an admin tab is open loses its
controls and the admin-only tabs. It reads only when the shell shows the person as an admin of that
workspace, as the account the shell shows (`forAccount`), and takes the answer only if it is for the
same login (the answer's session and the browser's shared login both match the ones the shell holds),
the same session, and the shell is still there. A refusal in another workspace that arrives while a
read is in flight is read after it, one more read for each such workspace, and refusals the read
already covers add none; that follow-up never starts once the login or session that queued it has
been replaced, and is skipped for a workspace the first answer already shows as a member's. The hook
is also the only place that publishes a snapshot of the person to the shell: reads run one at a time,
so the newest started is the newest taken. The new-workspace dialog publishes nothing and takes nothing
from the creation's reply but the new workspace's id and name; once the server has answered, it asks
the hook for one fresh read, started after the answer (after the read already in flight, if one is,
which may have read before the workspace was committed), and moves to the new workspace only when
that read shows it and the login that started the creation is still the browser's. When the login was
replaced or the shell is gone it does nothing at all. When the read succeeds but does not show the
workspace, it says the workspace was made, closes the dialog and offers to open it. Once the server has
answered the creation, the dialog never sends it again: when the read fails it closes at once with the
plain notice that the workspace was made, with no Open action, leaves the person where they are and
leaves the roles to the shell's next read, so a second click cannot make a second workspace.

A page is drawn in a *place* (`Place` and `PlaceContext` in `web/src/router.tsx`), the slot the
shell, or later a pane of the desk, gives it, and never assumes it is the only page:

- **Address.** A page and a `Link` move through `useNavigate()`, which is the place's own
  `navigate`, or the router's when there is no place; `usePlacePath()` is the place's path. Only the
  shell, the desk, `App.tsx` and the notification sync use the router's `navigate` and `usePath`
  directly.
- **Leave guards.** `useBeforeLeave` registers under its place (`null` when there is none), and a
  navigation or a Back asks the guards of the place the desk says is focused
  (`setFocusedPlace`). `beforeLeaving` (sign-out) and `navigateWholeApp` (a workspace switch, in
  the switcher and after "New workspace") ask every place's guard in turn, once each, and go on
  only if all agree; `navigateWholeApp` then changes the address without asking the focused place
  again. `askPlace(id, go)` asks one place, for example before its tab closes. The knowledge base's
  click guard acts only on clicks outside every other place, found by the `data-place` attribute on
  a place's root element.
- **Title.** A section reports its place's title with `usePlaceTitle(text)` (`web/src/router.tsx`):
  `PageHeader` at level 1 does (`titleText` when the title is not a string), and the screens that
  draw their own level 1 heading do (the conversations list, which gives an open conversation's own title
  instead, the knowledge base, the app builder's session), each withdrawing it when its page goes; the desk's tabs show it.
- **Width.** In the shell's one place, a page's layout answers to the viewport, as it always did:
  the page rules are media queries, and every threshold (the chat's 48rem, the board's 640px, the
  browser's 40rem) is the one the shell's three bands were drawn with, so the layout is the same at
  every width and root font size, which container thresholds could not be (the main column is the
  viewport less a rail or a sidebar of different widths, and `rem` in a container query follows the
  root font where a media query follows the browser's own). A page that must choose in script
  uses `usePageNarrow(ref)` (`web/src/media.ts`): the viewport with no place, and the width of the
  nearest `[data-place]` element in one. A pane of the desk is where a page's width stops being the
  viewport's: it makes its body a size container named `page` and adds the container rules for
  what its pages draw, and the AppExplorer's record list, which reads the viewport itself, needs
  the same. A thing drawn outside the page, in a drawer, is sized by the viewport, which is the
  right box for it: a rule for what a drawer holds stays a media query.

- **Wide** (over 56.25rem, 900px): the whole sidebar, `--width-sidebar` wide. A button
  beside the logo collapses it to the tablet's rail, and the page takes the width that is freed; the
  same button, then at the top of the rail, brings it back. It is one element in both states, so it
  keeps the focus, and nothing in the page is mounted again. The choice is kept in this browser
  (`taskto.sidebar`, `web/src/shell/sidebarCollapsed.ts`), not in the account, and has no effect on a
  tablet or a phone. The change is immediate, with no motion. The rail's look is one set of rules for
  both, `.ui-shell[data-sidebar="compact"]` in `Shell.css`.
- **Tablet** (over 48rem through 56.25rem): a rail of icons, about 60px, every target 44px. Each link's
  label is hidden from sight only, so it stays the link's name, and its tooltip, shown beside the
  rail, says the same. This also applies to a collapsed desktop, where the desktop switcher's
  tooltip starts with the name of the active desktop. The workspace switcher and the account show
  their avatars and keep their labels. The inbox count sits on the bell's corner. A pinned app is its avatar,
  with letters of its own (`initialsAmong`: "Equipment" and "Expenses" are EQ and EX), since a
  touch screen shows no tooltip and two hues alone mustn't be the difference. At 820px the rail
  gives a page with its own list and detail (conversations, the knowledge base, settings) the
  room for both; the labels would take a fifth of the width. A menu button at the top of the rail
  (drawn only in this range, `RAIL` in `web/src/media.ts`) opens the phone's drawer: the same
  sidebar, over a scrim, with its labels, counts and pinned apps' names, which a finger can read
  where a tooltip never opens; it closes on choosing a page, on Escape (the focus returns to the
  button) and when the window grows past the rail. The search button is an icon like the others,
  with no outline. The end to end suite (`web/e2e/app/shell.e2e.mjs`) checks in Chromium that every
  link of the rail has a name, and at 820px with touch that one tap on the menu button shows every
  destination in words and choosing one closes the drawer.
- **Phone** (48rem and narrower): a slim bar with the menu button, the logo's mark and Search, a landmark
  named "App bar"; the section's name is the page's own title under it (in Settings, Workspace admin
  and Server admin, whose title is the tab's, the line above it names the area). The sidebar is a drawer from the start edge, over a scrim: focus moves into it,
  the page behind it is inert, Escape (one no menu or dialog took) closes it, a press on the scrim
  closes it, and focus goes back to the button, or to the page when a link in it was followed.

### Under an app: About this app

Under the app, in the shell, one quiet area holds what is about the app and not part of it:
"About this app", a disclosure button in a heading (`AppAbout.tsx`). Inside it, each with its own
heading, are Follow-up steps (when the app set any going), Runs on its own (when it has schedules),
Records and changes (a "Show" button until opened, then the records panel; the header's More actions
menu opens the same panel, and opens the area with it) and Offline use. It is closed unless
something in it needs attention, and it stays mounted while closed so that each section can say so:
a section reports through `useAboutAttention`, and the area shows "Needs attention" and the names of
those sections beside its button, in a status that is there with the area closed. What counts: a
failed follow-up step; a schedule whose last run failed or whose list could not be read; for offline
use, offline data written by a newer version, a failed download, a newer release than the copy, a
release this client cannot run, a device nearly out of storage and a queued change that needs the
person. Notes that only describe a copy (own records only, cannot add records, truncated) do not
count. Once the person opens or closes the area, that choice stands; the area is held open while the
records panel is open, and closing it closes the records.

### An app on its own

An app also opens by itself, at `/w/{workspace}/run/{space}-{app}[-{screen}]`, in a browser tab or in
a window kept beside other work: the page is only the app, full width, with no sidebar, no phone bar
and no way to the builder; a top line has its name (the page's `h1`), its records and an "Open in
taskto" link to the same app inside the shell. The app page's header, at every width, has one button, "Edit with AI",
and a More actions menu with the rest: the records and changes, "Open in a
new window", a popup named for the app so each app has one window, "Open in a new tab", and, when
the person has allowed it, stopping the app from asking the agent for them; the app list's menu has
the window too. The shell reads this path before it looks for a section (a section
would rewrite it to the conversations), and signing in keeps it. It is the one page that owns the
browser tab's title: the app's name and the brand, put back when the page goes. Nothing is asked of
the server that the app page doesn't ask, so a person who can't read the app's space sees "This app
wasn't found" and no data.

The window is opened as a blank popup that lets go of its opener (`window.opener` is `null`, so the
app's page can't reach the page that launched it) and is then sent to the run address. The launching
page keeps the handle of each app's window: a second click navigates and focuses that window
instead of opening another, and a window the person closed is opened again. After the launching
page is reloaded the handle is gone, and the next click opens a window of its own.

The page asks again whether the person still reads the space each time its window comes to the
front, and when any response says the space or the workspace is gone (`space_not_found`,
`workspace_not_found`, announced by `api()` as the `taskto:access-lost` event). When they are, the
app, its records and the tab's title are removed at once and the same "wasn't found" page takes
their place; a check that fails for another reason (a network error, a server error) leaves the app
as it was.

Opened with no connection, the run address of an app downloaded on this device opens that app in
the offline view (the same local copy, queue and writer checks as the offline list), with the app's
name as the page and the tab's title and the same "Open in taskto" link; "Back to the downloaded
apps" shows the list. A run address of an app that isn't downloaded says so above the list.

## Conversation list shortcuts

With focus in the conversation list, Alt+Shift+N starts a conversation and Alt+Shift+F
opens search. Alt+Shift+Down and Alt+Shift+Up open the next or previous unread conversation
in the selected view, in order of most recent activity, wrapping at the ends. These shortcuts
leave text fields and menus alone.

**Mine** and **Archived** search your own titles and the newest 256 KiB of each transcript,
including archived conversations. **Shared with me** and **Shared archive** search only
conversations currently shared with you. Submit a phrase to search titles and individual
messages in batches of 20, including archived conversations. Choose **Search older
conversations** to continue even if a batch has no matches. A warning explains when
messages could be missing. Shared results stay in the open dialog and expire when the
tab is hidden or access can no longer be verified. See [search limits](api.md#searching-conversations).

## Command palette

Ctrl+K, or ⌘K on a Mac, opens a search from anywhere in the shell (`web/src/palette/`). It does not
open while a dialog is already open, and it takes the shortcut before the browser uses Ctrl+K for
its own search. The same search is a button under the workspace switcher, and on the phone bar, so
it can be opened without a keyboard. The hint reads ⌘K or Ctrl+K from the browser's platform: a
keycap inside the button, and again in the button's tooltip, on hover and on keyboard focus, which is
where the icon rail shows it.

### Keyboard hints

Advice about keys (the key label on the search button, "Enter to send; Shift+Enter for a new line"
above the message box, the palette's footer, the desk's Shift-click tip and its tab menu's key
list) is shown only where a keyboard is likely: `@media (hover: hover) and (pointer: fine)`. Such an
element carries the shared class `ui-keyboard-hint`, which `keyboardHint(className)` from
`web/src/ui/keyboardHint.ts` adds, and the class hides it everywhere else; a screen never writes the
media query again. The shortcuts themselves are not tied to the device: a hardware keyboard on a
tablet or a phone still uses them, and a hidden label never changes a control's accessible name.
`web/src/ui/keyboardHint.test.ts` checks the rule and the elements that carry the class.

The sidebar's search keycap is the one exception, in `web/src/shell/Shell.css`: above 48rem it also
shows where the browser reports no pointer at all (`pointer: none`, as on a virtual screen) and on a
touch laptop that has a mouse or a trackpad too. A device with touch alone still hides it. The
tooltip's keycap needs no rule, since a tooltip ignores touch.

The dialog is a combobox: the field and a list of options grouped as Actions, Apps, Boards, Spaces,
Documents, Cards, Records and Conversations. Arrow keys move through the options and wrap, Home and
End go to the ends, Enter opens the choice, Shift+Enter opens it beside (the desk's next pane, when
that opener is registered, and the same navigation otherwise; the footer hint names Shift+Enter only while the opener is registered), and Escape closes. The active option
scrolls into view. A private space is matched here against the translated label "Personal", which the
search itself does not know.

With nothing typed, the list is the actions and the last five things opened from the palette on this
device, kept per person and workspace and cleared on sign-out. Typing waits 150 ms and asks only
once the text has two characters; a newer query cancels the one still running. Actions are filtered
on the device, ignoring case and accents. They go to each section, start a conversation, build an
app, browse templates, switch workspace, set the theme, and open the tokens, sessions, members and
shared spaces settings (the last two only for an admin).

## The desk

On a wide screen (over 56.25rem) the shell's main area is a desk (`web/src/desk/`): one or more
panes side by side, each with a row of tabs, each tab any page of the app. Tablet and phone draw
one page at a time (see "Phone and tablet" below); a screen that crosses the breakpoint asks every
page's leave guard before the shell changes between the two, and keeps what it shows while a page
holds unsaved work; the change is made, without asking again, as soon as no page holds any. The shown
page is never remounted by the change: a page is drawn once into a host element of its own (`HeldPage` in `desk/Pane.tsx`), which the wide desk's pane
and the narrow desk's panel both take as their slot, parking it in between (`usePanelSlot`, with `moveBefore` where the browser has it, so an open dialog, a typed
draft and the focus stay), so a dialog open at 901 px is the same dialog at 899 px and back; the wide desk's other panes' pages are the ones that leave. The layout is the person's own, saved per workspace through
the desks API ([api.md](api.md#desks)), so it comes back on reload and on another computer.

- **The tree.** `layout.ts` holds the layout (a split of `row`s and `column`s, whose rows follow
  the writing direction, ending in groups of tabs) and the pure operations on it. Each returns the
  layout unchanged, with a reason, when its result would break a limit the server checks too (6
  panes, 20 tabs a pane, 60 in all, 3 levels, 2 to 4 children a split, sizes from 0.1 to 0.9).
  Closing the last tab of a pane removes the pane and a split left with one child gives way to it;
  the desk's only tab has no close button. A desk read from the server is used only if it
  passes the same rules and every path is in the workspace; otherwise the address is shown as one
  pane, and the stored one is left alone until the person changes something. A path longer than
  the 512 bytes the server keeps is shown, and saved as its section's address.
- **The desk's own rows.** While the desk has one pane with one tab, it draws neither the desk
  name row nor the tab strip, so the page starts at the top of the window. The desk menu (the
  desks, and creating, renaming, deleting and reordering them) is then in the sidebar under the
  search button, with New tab, Split to the side, Split below and the hint on opening beside; a
  new tab or split from it moves focus to the tab that appears, since the menu's button goes with
  it. From the second tab or the first split the name row and a strip in each pane are drawn, and
  the menu moves into the row (the menu's state, and any dialog open from it, stays). The pane has
  no `tabpanel` role while it has no strip. The narrow desk is unchanged.
- **Teaching the desk.** Nothing about desks is said while the desk has one tab. When the person
  themselves makes the second tab or the first split (not when a saved desk loads already
  holding several), a short tip (`DeskTip.tsx`, a polite `status` in the desk row) says what a
  desk is and how to open pages beside each other; it never takes the focus, closes with the
  keyboard (the focus goes to the shown tab only if it was on the tip), and stays closed once
  closed. Whether it was seen is kept in this browser's `localStorage` under the person
  (`taskto:desk-hint:<user>`), so another browser shows it once more; the server keeps nothing
  for it. The same sentences (`DeskExplanation`) are at the foot of the desk menu, on a wide
  screen and in the Tabs drawer, so they can be read again at any time. In the Tabs drawer the
  tip shows once the desk has two tabs.
- **The address.** It is always the focused tab's path. A change from outside the desk (a sidebar
  link, Back and Forward, a deep link, the inbox) goes to the focused tab, unless another tab has
  exactly that path, which is activated and its pane focused; when that replaces the page another
  pane shows, that page's guard is asked, after the focused page's, before the address changes
  (the router asks for both, so Back that is refused is undone as any refused Back is: the entry,
  the address and the focus stay as they were). Focusing a pane replaces the
  address, so Back walks addresses, not focus; focus that lands in a dialog of a pane, such as a
  guard's own question, is not a focus of the pane. A page in the focused pane navigates through the
  router, so the leave guards ask; a page in another pane asks its own place's guard first, and so
  does closing a tab, and closing a whole pane asks only the page it closes; replacing a pane's
  active page (another tab, a new tab) asks that page's guard. Splitting, to the side or below, asks
  nobody: the panes are drawn from one flat list keyed by the pane's id, each placed by its
  rectangle (`placements`, from the sizes of the splits above it) and not inside a wrapper per
  split, so a split or a collapse never remounts a page that stays and a draft in it is kept.
  Only the active tab of each pane is mounted.
- **Saving.** `useDesk` draws no page until the desk has arrived (or failed to, when the address is
  shown as one pane), so no page of the desk is ever replaced by the saved layout. It saves 800 ms
  after the last change, never before the desk has loaded and never after the session changed, one
  request at a time: a change made while a save is in flight waits for it. Each request carries the
  version the server last confirmed, and a reply never takes the version back (a stale one is
  ignored). The one exception is the page being hidden, which sends the newest layout at once, as a
  `keepalive` request, one version ahead of one still in flight; if that reaches the server first
  and is refused, it is sent again after the other. A refused save is said and sent again with the
  next change, never in a loop. When another browser saved first, its version is kept, and its
  layout is adopted only after every page's guard agrees, or, if a page kept its work, as soon as
  no page holds any (`whenNoGuards` in the router), without asking again; nothing is sent over it
  until then (the desk keeps what it shows, and saves again once its layout was adopted); a layout that is
  empty is adopted as one pane. Every reply is for the workspace and session its request was made
  in and is ignored after either changed, except that closing the desk of a workspace (a switch)
  sends its last change to that workspace and nothing to the new one.
- **Room.** A pane is never narrower than its strip needs (one tab with its close button, 44 px each
  on a touch screen, and the strip's padding: the cell's `min-inline-size`), by the strip wrapping
  its three buttons below the tabs and the panes' contents not widening their column
  (the page's panel and a terminal's screen, which xterm.js draws at a fixed pixel width, both have
  `contain: inline-size`). The panes sit
  in one CSS grid (`gridOf`: its tracks are the edges of every split, the columns
  `minmax(min-content, <share>fr)`), which keeps a pane's room as nested splits did; six panes fit
  the narrowest wide screen.
- **Sizes.** On the edge between two children of a split is a bar (`Resizer.tsx`, placed on the grid's line by `barsOf`, spanning only its split), a focusable separator with
  `aria-orientation`, and `aria-valuenow`, `aria-valuemin` and `aria-valuemax` in percent of the
  child before it. The arrows move it 5% in the writing direction (a row's are mirrored in
  right-to-left; a column's are Up and Down), Home and End go to the limits of the two children it
  sits between (0.1 and what they share less 0.1), and a bar already at a limit sends nothing. A
  drag captures the pointer, measures the part of the grid its split spans, follows the pointer in the writing
  direction and ends with the pointer that started it; only the primary button starts one. The
  bar's `touch-action` is `pan-y` on a row and `pan-x` on a column, never `none`, so a swipe along
  it still scrolls; on a coarse pointer its hit area is 48 px wide. Each change is `resize` in
  `layout.ts`, which refuses a path that names no split and sizes the server would refuse (a size
  that is not a finite number, as the server's `invalid_sizes`, among them), and returns the same
  layout (so saves nothing) for sizes that are already the split's. A bar never makes such a size.
- **Focused pane.** With more than one pane, the focused pane is marked by a line in the focus
  colour above its strip and `aria-current` on the pane; a lone pane has no mark. A tab never
  opened shows its section's name until its page reports a title.
- **Conversations.** On a wide desk, the first visible conversation pane in reading order holds
  the conversation list. A visible Conversations index tab takes priority. The list stays in place
  when focus moves between panes, and each chat keeps its own transcript and composer.
  In **Mine**, each conversation appears once. Questions come first, then running turns,
  unread conversations, quiet pins, other personal conversations and routine runs. Pins
  lead their group in the order you choose. Each group starts with up to 50 rows. If a live
  check fails, the row says **Checking status** while the list retries. **Select** lets you
  pin, unpin or mark several conversations read or unread. Pin order and read marks stay
  in this browser for this account and workspace and clear on sign-out. You can keep
  5,000 pins and 5,000 manual read exceptions per workspace. If a change exceeds either
  limit or browser storage is full, the list warns you and keeps the previous values.
  Rows outside the current view keep their settings. Pin moves stop at the last visible
  pin in a group until you show more rows.
  **Complete** moves an idle conversation into **Done**, collapsed by default. Unread replies stay in **Unread** until read. Completion
  follows the owner across devices. Expand **Done** to reopen a conversation, or send it
  a message to reopen it automatically. Archived conversations still require **Unarchive**
  before you can reply.
  **Hide list** and **Show list** move focus to the replacement button. With no selection,
  the wide personal list offers a first message beside it. An empty thread keeps its prompt
  near the composer. Once the conversation starts the composer stays at the bottom and
  messages start at the top so a growing reply leaves the question in place. Centre the
  header and composer in the pane at up to 1,040px. Align prose with their start at up to
  760px. A reply's code and tables start there too: code is as wide as the composer, and a table can
  reach the end of the transcript. A tool's details can use the full transcript width. A coding agent's
  work is a list of steps at the reading width: its narration as Markdown, each tool as an icon
  and one line, long input folded ([An agent's steps](#an-agents-steps)). The steps are read from the output's text, so they say what
  the output says and never that something was approved or failed. The lines the product itself writes there (a
  question, an answer, a sign-in, a restart, a switch of account) are stored in English and shown in the reader's
  language, only when the whole line is one the product writes (`web/src/conversations/cliNotices.ts`); the agent's words, tool names, input
  and output are never translated. **Show raw output** has the
  text as it was written. How this work shows is the person's choice (**Show agent activity** in Settings,
  Chat defaults), for every chat they open: collapsed (the default), open while working, or hidden. It covers a
  single output and grouped tools alike, and an area the person opens or closes by hand stays as they left it. Hidden
  leaves out only that work: answers, questions, approvals, failures, apps, routine proposals and
  changed files always show. Until the choice has been read, a chat shows the same as hidden. It is not the reasoning effort, which is what the model does.
- **Defaults of a new chat.** The chips under the message box show the agent, model, effort and permission the
  next chat really gets, before its first message. Each menu ends with **Use for new chats**, which
  keeps the choice shown; Settings, Chat defaults has them all on one page. A default that couldn't be used is told in
  a note there, in the message box's place, and at the top of the chat that started without it, except for the
  permission: the message box sends that the chat asks, so only a chat started without the box has that note, and
  no chat shows it once it allows everything. Only the message box and the person's own new chats from the palette, Files, a file's chat and a published document take them
  all; the app builder, a routine's repair and folder skills take the model alone.
- **Phone and tablet.** At or below 56.25rem the same desk (one `useDesk`, so nothing is fetched
  again and the saved layout is left as it is) draws `NarrowDesk`: only the page of the focused
  pane's active tab, with no strip, and, from the second tab or the first split, a **Tabs**
  button named with the count ("Tabs, 3 open"); with one tab there is no button and no bar, so
  the page starts at the top, as on the wide desk. On a phone the button is in the phone bar at
  the inline end (the bar's `trailing` slot, filled by a portal); on a tablet it is in a slim bar
  at the top of the main area. It opens a drawer
  from the inline end that lists every tab, grouped under "Pane 1", "Pane 2" in reading order,
  each with its section's icon, a close button (only on a tab whose pane has another, so a pane is
  never emptied and closed here: the narrow desk never changes the splits or their sizes) and the
  shown one marked `aria-current`. Choosing a tab, or closing the shown one, shuts the drawer
  first and then asks the shown page's guard, because a guard's question is drawn inside its page,
  and the page is `inert` while the drawer is open; closing a tab that isn't shown asks nothing,
  since its page isn't mounted. The drawer is a modal dialog (`Drawer`'s `modal`: `role="dialog"`,
  `aria-modal`, and every other child of `<body>` inert while it is open, the app bar too, so Tab
  and Shift+Tab never reach a covered control). It shuts at once when the screen turns wide, before the
  breakpoint's leave guard asks. Focus goes back to the Tabs button when the drawer
  closes, and to the page when the drawer was opened from the account menu and there is no button. The wide desk is `(width > 56.25rem)` (`WIDE` in `web/src/media.ts`), exactly the complement
  of the tablet's `max-width: 56.25rem`: a `min-width: 56.2501rem` would match at 900px in Chromium,
  which rounds lengths to 1/64 px. Only
  `active`, `focus` and the tabs change, so a wide screen finds the panes and their sizes as they
  were. The pages are not kept mounted across the breakpoint: the guard's question is what
  protects unsaved work there.
- **Named desks.** A person keeps up to 20 named desks beside the main one, for example one per
  client ([api.md](api.md#named-desks)). A slim bar above the panes holds the switcher
  (`DeskSwitcher.tsx`): a menu button showing the open desk's name ("Main desk" for the main one),
  with each desk (the open one checked), "New empty desk", "Save this layout as a new desk" (a copy
  of the open layout), and for a named desk "Rename this desk" and "Delete this desk", and
  "Reorder desks" (up and down buttons, saved together). Which desk is open is the choice of the
  device, kept in `localStorage` under the person and the workspace; the layout is the server's, so
  a named desk opens the same on another device. A desk that no longer exists, a stored value that
  is not an id, and an id that is not the person's all open the main desk and forget the choice.
  `?desk=<id>` on any address opens that desk, remembers it and is removed from the address, so a
  person can bookmark one. Switching asks every page's leave guard first (a refusal changes
  nothing), then remounts the desk, whose focused tab decides the address, where a reload keeps the
  address. Deleting the open desk asks first, then the guards, then deletes and opens the main
  desk. Every desk request goes through one wrapper (`deskApi.ts`) that notes the browser's login when the
  request starts, and a reply or an error that arrives after the person signed out or in again,
  as anyone, is dropped before any caller acts on it. A dropped layout load is asked again; a dropped
  layout save is never sent again and opens no prompt, whether it succeeded, failed or never arrived
  (only a success still records its version, so the next ordinary save, which carries the edits made
  since, is not refused for a stale one). A rename keeps the layout's version, so renaming never makes another device's layout
  save conflict, and asks again once with the stored version if it was stale. On a tablet and a phone the switcher is the first thing in the Tabs drawer, above the
  panes' lists, and it is reached from the account menu's **Desks** entry (drawn only while the desk
  is the narrow one; on a phone it also shuts the sidebar's drawer), which opens the same drawer,
  titled "Desks" and holding only the switcher while there is one tab, so named desks never depend
  on the Tabs button (`Shell` holds the request, `Sidebar` and `AccountMenu` draw the entry, and
  `NarrowDesk` opens the drawer from it); and the dialogs it opens are drawn outside the app root (which is inert while the
  drawer is open) so they can be used. Choosing a desk, and a created or deleted desk's switch,
  shut the drawer first and then ask the page's guard, as choosing a tab does, because the guard's
  question is drawn inside the page. Escape shuts the open menu, then the drawer, which gives
  the focus back to the Tabs button; a dialog's Escape and Cancel leave the drawer open.
- **Opening beside.** A page can be opened in another pane instead of replacing the one the person
  is on. On the wide desk, Shift+click (alone: Ctrl, Cmd and Alt keep the browser's own meaning) on
  any in-app link, a plain click on a link the agent writes in the chat (only a page of the
  conversation's own workspace on this origin is a link; other workspaces, other origins and
  anything that is no page stay text or external) or on the chat's "Open the app", and the **Open
  beside** button on documents, cards, launched apps and linked changes and files in chat all use
  `useOpenBeside` (the desk registers its handler in `desk/open.ts` while it is wide and loaded;
  without it, Shift+click is the browser's and a chat link navigates in place, and the button is
  not drawn). `openBeside` in `layout.ts` takes the first that fits: a tab of another pane with
  exactly that path is activated (a duplicate in the source pane is not); else a tab opens in the
  next pane in reading order; else the source pane splits at its inline end; else, when no pane can
  be added, a tab opens in the source pane, which keeps its page as a tab. It never replaces what
  the source pane shows, and when nothing fits the address navigates as a plain link does. Focus
  stays in the source pane when the link was in a pane, so the person can keep typing in the chat,
  and moves to the page that opened when the link was outside the desk (the sidebar, the pins), which
  then also becomes the address. The leave guard of the page the change replaces is asked first (the
  next pane's shown page, or an activated tab's pane's), and a split asks every page's, as a
  split does anywhere; the page the link was in is never asked, because it stays.
- **Moving tabs.** Every move is a pure operation in `layout.ts` (`moveTab`, `moveTabToSplit`,
  `neighbour`, `neighbourOnSide`, `closeOthers`) that returns the layout unchanged, with a reason,
  when its result would break a limit; `moves.tsx` runs them for the drag, the keyboard and the tab
  menu alike, so the three can't differ. A tab is `draggable` when the desk has more than one, and
  carries only its own type (`application/x-taskto-tab`, never `text/plain`), so a text field, the
  composer and the boards' own card drags never take it, and a drag of files, of text, or of a tab
  from another window is ignored by the desk (no `preventDefault`, no overlay). The drop targets are
  each tab (before it), the empty end of a strip (append) and the pane's body, whose outer quarter
  at each edge splits the pane there and whose middle moves the tab into it; the edges are logical,
  so in a right-to-left desk the start edge is on the right. The overlay (`desk-drop-zone`) shows
  the zone the pointer is in, as a translucent mix of the accent (or, refused, the danger) role with
  a solid edge, so the page under it stays readable; when the move would break a limit (20 tabs a pane, 6 panes, sizes
  below a tenth) the zone is drawn as refused and the drop isn't allowed; a drop onto the spot the
  tab is already in shows nothing. While a tab is dragged, the pages of the panes ignore the
  pointer, so a page that takes drops (a frame) can't swallow it. Reordering inside a pane only
  changes the order: the pane's shown tab and the focused pane stay as they were, so no page is
  remounted and none is asked. A move between panes or into a new pane keeps the moved page
  mounted: each shown page is drawn in one layer keyed by its tab and placed into its pane, so the
  move only changes which pane holds it, its draft stays and its own leave guard is not asked.
  Every other page is asked first. The move waits for each answer, and when it
  is let go it is planned again on the layout of that moment: every page it would now close that
  was not asked yet (one opened while it waited) is asked, until none is left, and any one
  refusing cancels the move, so a draft that began during the wait is never closed unasked. The tab keeps its identity, becomes the active
  tab of its new pane and that pane is focused; focus goes back to the moved tab, and a polite live
  region says where it went ("Boards moved to pane 2 of 3") or that it can't go there, every time:
  each sentence is queued, and the region is emptied before each and the sentence put back 40 ms
  later, so two moves inside that gap (key repeat) are both said, in order, and the same words
  twice are two separate updates and are heard twice. A reorder inside a pane that isn't the focused one
  doesn't move DOM focus there (that would focus the pane and replace the address); a move from
  the keyboard happens in the focused pane, so focus stays on the moved tab. The saved layout is
  the desk's usual save.
- **Keyboard.** The strip is one tab stop (the selected tab and its close button; the others are reached with the
  arrows, mirrored when right to left, `Home` and `End`, and Enter or Space activates, `Delete`
  closes). `Alt+Shift` and an arrow on a focused tab moves it to the pane on that side (ArrowRight
  is the end side in a left-to-right desk and the start side in a right-to-left one; Up and Down
  are above and below), and splits its pane to that side when there is none. `Ctrl+Alt` (`⌘+Alt`)
  with Left or Right moves focus to the previous or next pane in reading order; it is left alone
  while a dialog is open and in text fields, so the composer and the editors keep their keys. A
  tab's menu (the chevron beside its close button, right click or the context menu key) has the
  same moves: to the next and previous pane, earlier and later in the pane, a split on each of the
  four sides, close the other tabs of the pane and close, with the shortcuts in a line at its end;
  each is off when it would change nothing or break a limit. With five panes or more the chevron
  is not drawn (it keeps no width, takes no tab stop and hands its focus back to the tab, and stays
  in the accessibility tree) so six panes still fit the narrowest wide screen with 44 px targets;
  the menu is still there, and right click and the context menu key open it with every move. On a
  touch screen (`pointer: coarse`) the shown tab of each crowded pane keeps its chevron as a real
  44 px button, and the close button goes to a second line of that tab when the pane is too
  narrow for both, so a tap opens the menu with every move; the other tabs' chevrons stay tucked
  away.
- **Not yet.** The skip link landing on the focused pane, and touch dragging (a phone or tablet has
  one pane), come after this.

## The logo

The sidebar, the phone's bar and the login screens show the logo (`web/src/BrandLogo.tsx`): a folded
paper plane, as in the website's illustrations, then "taskto.ai". The plane's shape is written once, in
`web/src/brandMark.json`, on a square of 64 units: two wings, the keel that hangs between them and the
small fold behind it, with the two creases for a drawing in one colour. The website's rule is that the logo stands in for the name, so the app shows it too,
with its own name as the image's label. The wings and the name take the page's text colour (ink on
paper, cream on night); the keel and ".ai" are the logo's green, and the fold behind the keel is that green at 60%.
On the pine sidebar and the phone's bar ".ai" takes the lighter `--shell-highlight`, and the keel keeps the logo's green
(`--shell-fold`), so that the fold stays clear between the pale wings.
The rail and the phone's bar show the mark alone: a square box crops the drawing to its first 64
units.

**The shell never overflows**, from 320px up, whatever the workspace is called. The phone's bar holds
only the menu button and the mark, which keep their size. In the sidebar, and so in the drawer, the switcher's avatar and chevron keep
theirs and the workspace's name gives way the same way, with the whole name as the switcher's
tooltip and in its accessible name; a long account name or email is cut the same way. Names
people write (a workspace's, a person's, a pin's) keep their own direction (`dir="auto"`), so a
Latin name in a right-to-left page loses its end, not its start, to the ellipsis. A pinned
app's label is cut too, its whole name its tooltip in the rail. `web/src/shell/shell.test.tsx`
keeps the parts and the tooltip; check the look in a real browser at 320, 390, 820 and 1440px
with a name such as "Operations and Field Services", in both themes.

## The apps renderer

An app's own screens are drawn by the A2UI renderer from what the agent wrote; the app can't change
the renderer or what an app's definition may say. The renderer styles itself from `--a2ui-*` custom
properties with defaults of its own (a blue primary button, grey borders, 16px text).
`web/src/ui/a2ui.css` sets them on `:root` from the tokens and the roles: the interface's type sizes
(14px), its spaces, edges and radii, rounded buttons and choice chips, Input's text box for fields and dates,
Field's label, a card as a panel, the display face for titles. What a variable can't say is the
rules under `.ui-app` at the end of the same file, the element `AppView` draws an app in: the
control heights (36px, 44px on a touch screen, a field's text 16px there), the library's focus ring
on every control instead of the renderer's change of border colour, the primary button's accent edge
and pressed tint, the disabled button's neutral fill and the error text as Field's. These rules
apply across both themes and all brands. `web/src/apps/theme.test.ts` checks that every renderer
component the server's catalog allows is themed, that each control gets the ring and the touch
height, and that every colour variable is a role; `web/e2e/app/app-rings.e2e.mjs` checks in
Chromium that no ring is cut, in a launched app and in a Home widget. A box that clips (one that
scrolls) cuts what reaches past it: so the row of tabs scrolls sideways only and draws a tab's ring
inside the tab, the launched app's panel scrolls inside its padding, and a screen in a Home widget
doesn't scroll itself (the widget's body does) and keeps 8px of room for a focus ring.

The file is in no layer on purpose. The renderer adopts its defaults (`:where(:root) { … }`) and each
component's rules (`a2ui-basic-button .a2ui-button { … }`) at run time, in no layer and after the
page's own stylesheets; a rule in no layer beats every rule in one. So the overrides are in none
either, and each takes one more class than the renderer's rule it overrides.

The renderer colours several things with its primary, which is the accent (leaf, or mint in dark): a borderless button's text,
a focused field's border, the picked tab, a slider's thumb, a check box's mark. Each is pointed at a
token that can be seen on the page in every brand instead (the link or focus colour): a light accent there
could vanish into it. When the renderer gains another use of its primary, check it the same way.

A button's label is a Text component, and the renderer colours Text from `--_a2ui-text-color` (a
caption, from its own muted colour, over that). So the label is pointed at the button's ink: the
borderless button sets that variable to the link colour as well as its own `color`, a disabled one to
the muted text, and a label in a button inherits it in every variant, so a caption on a primary button
uses the same label (white in light mode, 8.6:1; night in dark mode, 12.8:1).

taskto.ai's own components in an app (`web/src/apps/catalog.tsx`) are styled with the screens
(`web/src/apps/AppView.css`): a number (`Stat`, drawn by `StatTile.tsx`, which chat replies share) is a tile, its label small and muted over a large
value with tabular figures, and tiles in one of the app's rows wrap onto the next line when there
isn't room.

Charts (`web/src/apps/ChartView.tsx`; `Chart.tsx` is the apps' component around it) are plain SVG with no library and no colour of their own: a
series is drawn in a label colour role, in order blue, green, violet, amber, pink and teal
(`.ui-chart-s1` to `.ui-chart-s6` point `--ui-chart-color` and its `-soft` twin, the area's fill, at
the roles), so a chart follows light, dark and every brand and prints. Colour is never the only
carrier: the legend names each series and a table of every number sits beside the picture for
screen readers. The drawing's text sits inside the SVG and scales with it, so its width is capped.

## Installed app

`web/public/manifest.webmanifest` sets `theme_color` and `background_color` to cream (`#faf8ef`).
The `theme-color` metas in `web/index.html` use paper in light mode and night (`#111110`)
in dark mode. The metas follow the OS through their media queries in the System theme.
When the person picks Light or Dark in the account menu, `web/src/theme.ts` sets both metas to that
theme's colour (and System puts back each one's own), so the browser's address bar and status bar
follow the app's choice, not the OS's. The two colours are `THEME_COLOR` there, which a test keeps
equal to the default brand's `--color-bg`, the metas and the manifest. The icons are one app tile: a logo-green
(`#00a86b`) square with the logo's plane, its wings white and its keel in ink.
`node web/scripts/make-icons.mjs` draws them all from `web/src/brandMark.json`: `icon.svg`, the PNGs beside it, the
desktop app's tray pictures (`desktop/tray/`, where the macOS templates are one colour with the creases cut out) and the
Windows installer's `taskto.ico`. Run it after a change to the shape, and commit what it writes. The phone's bar is light, so the iOS status bar is the default one (dark
text), not `black-translucent`, whose white text it would hide.

## Capturing the screens

A pull request that changes how the app looks attaches its captures from before and after.
`make screens` makes them: it builds, starts the server on an empty temporary data directory and a
free loopback port, seeds sample data through the HTTP API (invented names and `example.com`
addresses only: documents, cards with labels and due dates, comments, a shared space with boards,
a second person who joins and assigns the owner a card and mentions them, so the inbox has
notifications, a pending invite, an access token, apps installed from the templates and published
(a template whose draft declares an integration slot stays a draft, since publishing it needs an
admin's approval of an integration the seed doesn't make), Home widgets and pins, conversations), and visits each screen in Playwright's Chromium (`web/e2e/screens.mjs`). It
stops the server and removes the data directory when it ends, also when a step failed or it was
interrupted (Ctrl-C, `SIGTERM` and `SIGHUP` stop and reap the server, close the browser, remove the
directory and exit with 130, 143 or 129). CI never runs it. The seeding uses the script's own HTTP
client (the session cookie stays in memory), and a failed call is reported as its method, path
and status only, never a header or a body.

The PNGs go to `web/screens/`, which git ignores, as `<size>-<theme>/<screen>.png`: `desktop`
(1440x900), `tablet` (820x1100) and `phone` (390x844), each `light` and `dark` (the browser's colour
scheme, as a person's system sets it). The names are the same on every run, so a run on the base
branch and one on the change can be compared file by file, for instance `desktop-dark/boards.png`.
The screens are the first-run setup and the sign-in, every section empty, then with the sample data:
Home and its customise mode, the conversations (the list, and one with messages), the knowledge base
(the list, a document, the editor, search results), the boards (a board, a card open, adding a
card), the apps (the list, the templates, an app open, an app that uses every component of the
renderer, at its top and at its end, the builder), the inbox, every tab of Settings, the account
menu, and on the phone the menu drawer. Each is the browser's window, not the whole page, so what
scrolls out of view is not in it. A picture is saved only once the screen's own ready check is on
the page (a heading, a control or a seeded item that only that screen shows, in English): a screen
that shows something else, such as an error page or another server's, is a failed capture and the
run exits non-zero. The sample dates are relative to the day it runs, so "overdue" and "soon" read
the same every day; the times of conversations are the time of the run, so those differ between two
runs.

When the browser logs an error or a request fails, the script lists it with the capture it
happened in, and it exits non-zero when a screen could not be captured or the list of pictures (the manifest) could not be written (`--strict` also fails on
what the browser reported). Options, by flag or environment variable:

| Flag | Variable | |
|---|---|---|
| `--out DIR` | `TASKTO_SCREENS_OUT` | Where the PNGs go (default `web/screens/`). The script replaces only the files it writes, which it lists in `.screens-manifest.json` there (another file already at a capture's path fails that capture and stays): a capture that failed or was skipped loses its old picture, a full run that failed nowhere also removes the pictures an earlier run listed and this one didn't write, and no other file is ever deleted. |
| `--only TEXT[,TEXT]` | `TASKTO_SCREENS_ONLY` | Only the captures whose name contains one of the texts: `desktop-dark/`, `boards`, `phone-light/drawer`. |
| `--responsive` | | Add six more viewport sizes in both themes and a narrow desk pane inside each desktop layout. |
| `--list` | | Print the capture names and stop. |
| `--strict` | | Fail on anything the browser reported too. |

With `make`, pass flags in `SCREENS_ARGS`: `make screens SCREENS_ARGS="--only desktop-light/boards"`.
`TASKTO_SCREENS_BIN` runs another binary than `bin/taskto`.

For a layout change, compare the same work across viewport sizes. For example, run
`make screens SCREENS_ARGS="--responsive --only /home,/apps,/server-status-up-to-date,/desk-narrow-pane"`.
Use `node web/e2e/screens.mjs --responsive --list` to see the names before choosing a smaller set.
The extra sizes in CSS pixels are `compact` (320×568), `landscape` (844×390), `laptop` (1280×720),
`monitor` (1920×1080), `wide` (2560×1080) and `ultrawide` (3440×1440). The first two have touch.
The landscape viewport fits the tablet rail. On a desktop, `desk-narrow-pane` shows Home in a
phone-sized pane beside Apps. Its layout is supplied to that tab alone, so the different widths
can be captured together without changing the saved desk.

Compare the same account and state in both themes. Check the inline start of the title and
body as you switch between related screens, then try a long label and a narrow split. Reach
the last action with the keyboard at 200% browser zoom. Record browser zoom, simulated touch
and physical device checks separately. For loading states, run
`pnpm --filter @taskto/web exec playwright test loading-shift.e2e.mjs` against the built server binary. A screenshot
of the finished page cannot show what moved while the requests were in flight.

**Synthetic states.** The open conversation uses a browser-local transcript and tool result;
no agent or provider is run. The update and backup captures use synthetic API responses, never a
host's status. Check `server-status-up-to-date` for “Backup succeeded” and
`server-status-backup-stalled` for both a missed night and an out-of-date report. Once the page
settles, each Server health capture scrolls just enough to show the backup status if needed.
The Files & Docs landing and My files use the seeded personal and shared spaces. Real agent streaming,
permission approvals, browser hand-over, actual updates, backup and restore still need their own
live walkthroughs. The captures do not exercise those operations.

When you add a screen, add it to `SCREENS` in the script with its `ready` check; its test
(`web/e2e/screens.test.mjs`, which runs in `pnpm run test` and needs no browser) checks that names
are unique, that every screen has a ready check and that every Settings tab is there. The same test
covers starting and stopping the server against fake server processes, the cleanup on a signal, the
HTTP client's error text and what is left in the output folder.

## A settings page

Settings, Workspace admin and Server admin share one layout, in `web/src/settings/Settings.css` and
`parts.tsx`, so no page sets its own widths, gaps or markers.

- **One edge.** The title, the row of pages, headings, filters, cards, notices and lines of text start
  at the same line. Cards, notices, tables and the row's rule also end at one line, the page's.
- **One width for what is read or typed.** Text, fields, forms and filters take up to `--width-field`
  (560px), by one rule. A form as wide as its table, such as the audit log's filters, has the class
  `settings-wide`.
- **Equal gutters, scrollbar included.** From the menu's width up the page keeps the scrollbar's room on
  both sides (`scrollbar-gutter: stable both-edges`). Folded, where the menu is a picker, the scrollbar
  takes its room out of the end gutter (`--settings-gutter-end`), so the content stays centred and
  doesn't move when a page gets long enough to scroll.
- **One level of pages, then one line of filters.** Under the row of pages comes a `FilterRow` of
  labelled `Select`s and a search field, never a second row of tabs or a segmented control.
- **A server setting reads across:** its name, its value right after it, and a quiet **Edit** at the
  end, whose accessible name says which setting it edits. Names, values and actions each keep one line
  down the list; in a narrow pane the value goes under its name.
- **A row's status and actions wrap together to the inline end** when they don't fit beside its title
  (`.ui-row-end` in `web/src/ui/Rows.tsx`, guarded by `web/e2e/app/settings-layout.e2e.mjs`).
- **When a change takes effect is said in words, once.** If all or most settings of a list need a
  restart, one line above the list says so and only the others say **Applies at once**. Otherwise the
  few that need one say **Needs a restart**. A lock marks a value fixed where the server is started, and
  only in a list that has values to edit.
- **What folds is a `Fold`:** our chevron, never the browser's triangle, 44px high on a touch screen. Its
  content stays in the page, so a form in it keeps what was typed.
- **An empty list is an `Empty`:** a card with one line, or a title, a line and the action that adds the
  first one.
- **Headings are sizes of `Section`:** level 2 for a part of the page, level 3 inside one.

`web/e2e/app/settings-layout.e2e.mjs` measures these on every page at 1440, 1024, 768, 390 and 320px,
with a scrollbar that takes room.

## Settings areas

Settings are three areas, each with its own page and its own entry at the foot of the sidebar,
so nobody reads past what they can't change:

- **Settings** (`/w/{id}/settings/…`), everyone: their account (profile, password, sessions,
  access tokens, computers, their data) and what they use in this workspace (notifications,
  AI services, coding agents, cloud files, skills, search, dictation, storage), and About.
  What the workspace gives them there (its AI services, shared coding agent accounts, skills, search
  model and dictation engine) is shown, never changed, even to an admin.
- **Workspace admin** (`/w/{id}/admin/…`), a workspace's admins: the workspace (general, members,
  shared spaces, audit log, its export), what it gives its members (AI services, shared coding
  agent accounts, skills, search, dictation, voice, storage), and the integrations with their approvals
  and events. A tab of the same name in both areas (`providers`, `skills`, …) is one component
  with a `scope`, `mine` or `workspace`; an address keeps the area it names.
- **Server admin** (`/w/{id}/server/…`), an admin who runs the server (the operator): updates,
  backups and the CLI worker, then the server settings, one page per question they answer (address and
  email, accounts and sign-in, storage and retention, network access, agents and tools, voice, server
  setup, which is read-only). The old `/server/limits` and `/server/host` open `retention` and `setup`.

`web/src/settings/areas.ts` is the one list of which tab is in which area. An address of a tab in
another area the person has is replaced by that area's (an old `/settings/members` becomes
`/admin/members`, `/settings/server` becomes `/server/email`); a tab or area the person doesn't
have is replaced by the first tab they do.

