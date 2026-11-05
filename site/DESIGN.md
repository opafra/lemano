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
bars. The page is light by default and follows the system's dark mode.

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

- At the foot of the hero, `layouts/_partials/generations.html` lays out
  the lines of a real `lemano history` output from left to right: the
  number, the trigger, the status, the time and the summary, the newest
  generation in yellow, a run that wrote no generation dashed and
  numbered "–". On a phone it stays one row and scrolls sideways.
- Between the sections, `layouts/_partials/rule.html` repeats it small,
  one generation longer at each section, the newest in yellow.
- Each terminal's title bar carries three small squares, the newest in
  yellow.

## Structure of the home page

1. Hero: headline, one line, a yellow main action and an outlined second
   one, a note on what Lemano writes; a terminal with a real diff beside
   it; the generation strip under both.
2. Three sections, each a real terminal with two or three lines of text:
   the daily summary, the check against Ansible (on the one dark band,
   where the widest terminal sits) and a revert.
3. Install: the steps as a short list of terms, beside the commands and
   the target file.
4. Questions that open in place.
5. A closing band in yellow with one action.
6. The footer: mark, one line, the theme switch, and three columns of
   links (Docs, Community, Project).

## The documentation home

`content/docs/_index.md` is plain Markdown: one heading per group (Start,
Daily use, Ansible, Reference, Security and code) and, under it, a list
whose items are a link and one line. `docs-home.css` shows each list as a
grid of cards (title, line, the whole card a link), so that the page
stays readable as Markdown.

## The terminal

A dark panel with a title bar (what runs), the prompt, the command and
its output, and a 1px hairline. The output is real, copied from Lemano's
documentation and trimmed with `...`; never invented or edited. Lines
keep Lemano's markers: `~` changed, `+` added, `-` removed. Commands can
be copied with one click. On a phone a terminal scrolls sideways rather
than wrapping. A file (the target file) is shown in a light panel.

## Never

Badges above the headline, rows of numbers, grids of identical cards
with an icon on top, numbered steps, gradients, glows, shadows, blurred
or glass panels, purple, all-caps labels, emoji, logos of other
companies, testimonials, fade-in effects, numbers that were not measured,
and claims the code does not make true.
