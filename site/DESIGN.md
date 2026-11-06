# Design of the website

The documentation pages keep the theme's structure with Lemano's type,
colours, mark and footer. The home page is a page of its own,
`layouts/home.html` with `assets/css/home.css`, loaded on the home page
only. The documentation home lays its links out as cards with
`assets/css/docs-home.css`, loaded on that page only.

## Type

IBM Plex Sans for text and headings, IBM Plex Mono for code, terminals
and the generation strip, on every page. Both are served from
`static/fonts/` (latin subset; Sans in weights 400, 500, 600 and 700,
Mono in 400 and 600) under the SIL Open Font License 1.1, declared in
`layouts/_partials/custom/head-end.html` and set as the theme's
`--hx-font-sans` and `--hx-font-mono`. Nothing is loaded from another
server.

## Colour

Ink on paper, and one accent: yellow.

| Token | Light | Dark |
|---|---|---|
| Paper (page) | `#f7f6f1` | `#0e0e0d` |
| Paper 2 (bands, table heads) | `#eeece4` | `#161614` |
| Card | `#fdfcf9` | `#151513` |
| Ink (text) | `#141412` | `#f2f1eb` |
| Ink 2 (secondary text) | `#4a4843` | `#b3b1a8` |
| Hairline | ink at 14% | ink at 13% |
| Yellow | `#ffd915` | `#ffd915` |
| Deep yellow (underlines on paper) | `#b58f00` | `#ffd915` |

Yellow is a fill with ink text on it (the main button, the newest
generation, the active item of the sidebar, the closing band, selected
text), an underline under a link, or a marker; it is never the colour of
text on a light background, where it cannot be read. All text meets
WCAG AA contrast in both themes. Cards are a hair lighter than the page,
with a 1px hairline; there are no shadows, glows, gradients or blurred
bars. The page is light by default, whatever the system's setting; the switch
in the navigation, an icon beside the search (and again in the footer),
turns it dark, and the browser remembers the choice.

Terminals are dark in both themes: text `#ecebe4`, commands white,
prompt and changed lines yellow, added lines `#9fd49a`, removed
`#ff9585`, dim `#8f8d84`. In the documentation, what is typed and what a
command prints (shell, console, text and plain blocks) sits in the same
dark blocks; files (YAML, JSON, INI, cron) sit in light blocks.

## Mark and wordmark (temporary)

`layouts/_partials/mark.html` (inline) and `static/images/lemano-mark.svg`
(also the favicon): three bars stacked, the newest generation on top in
yellow, the older ones fainter. The wordmark is "lemano" in lowercase,
bold. Both are temporary until a designer makes the real ones. They
appear in the navigation, the footer and the favicon.

## The generation strip

Lemano's own idea, used as the home page's one repeated element: numbered
generations, each linked to the one before it.

- In "How it works", after the diagram has said what a generation is,
  `layouts/_partials/generations.html` lays out the lines of a real
  `lemano history` output as a list in one box, under the command that
  printed it: one row per line, the number in a small square at its
  left, the summary, then the trigger, the status and the time as the
  command prints them. Each number is joined to the one above it, the
  newest square is yellow, and a run that wrote no generation has a
  dashed square numbered "–". Each summary is shown whole; on a phone the
  list stays a list.
- Between the sections, `layouts/_partials/rule.html` repeats it small,
  one generation longer at each section, the newest in yellow.
- Each terminal's title bar carries three small squares, the newest in
  yellow, and a revert's plan ends on the generations it leaves.

## Structure of the home page

The page puts the value first, then the mechanism: what Lemano is for and
what it works with, one section per job, then how a pass works. Each fact
appears once: what Lemano does is told by the sections for its jobs, not
listed again before them. Each section shows its point in the form that fits it, all of it
real output or facts from the documentation. There are two terminals on
the page, the hero's and the install commands; nothing else is drawn as
one. A heading and its text are never split into two columns: the text
sits under its heading.

1. Hero: the headline, the lead and the two actions in one column on the
   left, and beside them on a wide screen (under them on a narrower one)
   a terminal with one session on one server: the daily summary names a
   file edited and a package installed, and the login account the
   server's logs give for each; the diff shows the file's lines; the
   revert's plan puts the file back and reloads the service. The session
   is written in the exact formats the command prints, trimmed with
   `...` where a part adds nothing to the story; attribution names an
   account, never a person.
2. Works with: the heading and seven plain columns in two rows, each a
   name and one line from the documentation (the systems it is tested
   on, OpenSSH and the ssh config, Ansible, systemd timers or cron,
   Prometheus' node_exporter, Docker and Podman, coding agents), each
   name a link to its page. Names in text, no logos.
3. The jobs, each text beside one figure of its own form:
   - the server nobody looked at: the hourly timer, then the summary it
     writes, showing a server not read with its blind window open (the
     hero has already shown a changed one), and the quiet day's one line
     in the text;
   - the check against Ansible, on the one dark band: the five states as
     a legend, and one host's check as a table (state, object, task or
     reason), with the counts and the coverage above it; under the
     legend, one line names the other uses (record, codify, export), each
     a link, and the Ansible overview;
   - the hero's revert continued, as its plan in two columns: the nginx
     file and the lines that go back, the reload and the plan line, then
     what was applied, the generation it records and how it was
     approved; the text tells of the check before each write and the
     trial.
4. How it works: a diagram in inline SVG
   (`layouts/_partials/how-it-works.html`), drawn in the page's ink with
   the newest generation in yellow: your machine with Lemano and its
   store, one SSH session, the server; generation N+1 chained to N; the
   commands that read the store. It is drawn twice, across on a wide
   screen and down on a phone, so that its text keeps its size. Under it,
   one server's history (the list above) beside what it shows, then
   what a pass reads: each kind and what it covers, as the kinds
   reference says, in columns, and the facts a pass records. On a phone
   the kinds are listed by name in two columns; the kinds page has the
   rest.
5. Install: the heading and what lands in `bin/`, then the steps beside
   the commands, with a link to the quick start for the target file.
6. Questions that open in place, beside a short introduction.
7. A closing band in yellow with one action.
8. The footer: mark, one line, the theme switch, and three columns of
   links (Docs, Community, Project).

## Sizes

Code and output are set at 0.85rem or more everywhere, on the phone too;
nothing is shrunk to make a long line fit. A long line scrolls sideways
in a terminal, and wraps in a table or a report.

## The documentation home

`content/docs/_index.md` is plain Markdown: one heading per group (Start,
Daily use, Ansible, Reference, Security and code) and, under it, a list
whose items are a link and one line. `docs-home.css` shows each list as a
grid of cards (title, line, the whole card a link), so that the page
stays readable as Markdown. A search field opens the page
(`layouts/_partials/custom/content-begin.html`); it opens the same
search as the one in the navigation.

The groups, and the sidebar, follow the order a reader meets the pages,
not the alphabet: the Ansible guides start from their overview. The
order and the shorter sidebar names live in
`content/docs/_content.gotmpl`, since the files under `docs/` carry no
front matter (GitHub would show it).

## Search

The theme's search, over every page of the site, with an index built
with the site. Its library, FlexSearch, is served from
`assets/lib/flexsearch/` with its licence beside it; nothing is fetched
from another server, at build time or in the browser. The dialog takes
the site's ink and yellow: a match is underlined, the selected result
marked in yellow at its edge.

## The terminal

A dark panel with a title bar (what runs), the prompt, the command and
its output, and a 1px hairline. The output is copied from Lemano's
documentation or, for the hero's session, written line by line in the
formats the command prints; it is trimmed with `...`, and never holds a
line, a field or a wording the command does not print. Lines
keep Lemano's markers: `~` changed, `+` added, `-` removed. Commands can
be copied with one click. On a phone a terminal scrolls sideways rather
than wrapping.

## Never

Badges above the headline, rows of numbers, grids of identical cards
with an icon on top, numbered steps, gradients, glows, shadows, blurred
or glass panels, purple, all-caps labels, emoji, logos of other
companies, testimonials, fade-in effects, numbers that were not measured,
claims the code does not make true, text shrunk to make it fit, cut
summaries, the same form (a terminal) in section after section, and a
headline in one column with its text and actions in another.
