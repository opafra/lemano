# Design of the website

The documentation pages keep the theme's own design with Lemano's mark,
accent colour and footer. The home page is a page of its own,
`layouts/home.html` with `assets/css/home.css`, loaded on the home page
only.

## Mark and wordmark (temporary)

`layouts/_partials/mark.html` (inline, takes the colour of its text) and
`static/images/lemano-mark.svg` (the favicon): three bars stacked, the
newest generation on top at full strength and the older ones fainter.
One colour, no gradient, readable at 16 px. The wordmark is "lemano" in
lowercase, extra bold, in the theme's font. Both are temporary until a
designer makes the real ones. They appear in the navigation, the footer,
the favicon and, large, beside the home page's headline.

## Colour

The home page has three palettes, chosen with `params.home.palette`
(`a`, `b` or `c`; `a` by default) until one is kept:

| Palette | Hero | Accent |
|---|---|---|
| a | navy `#06111f` to `#0d2442` | blue `#3b82f6` |
| b | charcoal `#121110` to `#24201b` | amber `#f5a623` |
| c | black `#090909` to `#1b1b1b` | signal orange `#ff5c29` |

The hero has two soft radial lights in the accent's hue on its base
colour. No gradient text and no glow. The documentation's primary hue is
blue (217°).

Terminals are dark in both themes: text `#e6e9ef`, prompt and added
lines `#7ee0a1`, changed `#f5c26b`, removed `#ff8f86`, dim `#8b95a5`.

## Type

The theme's font for text; IBM Plex Mono for terminals, from
`static/fonts/` under the SIL Open Font License 1.1. Nothing is loaded
from another server.

## Structure of the home page

1. Hero band: headline, one line, a filled main action and an outlined
   second one, the mark large on the right, then one large centred
   terminal with real output.
2. A grid of nine short cards, each with one line icon from the theme's
   set: what Lemano covers.
3. Two sections of text beside a terminal, on alternating backgrounds.
4. Install: three numbered cards, then the commands in terminals.
5. Questions that open in place.
6. A closing band in the hero's colours with one action.
7. The footer: mark, one line, the theme switch, and three columns of
   links (Docs, Community, Project).

## The terminal

A dark panel with a title bar (three dots and what runs), the prompt,
the command and its output, outlined and shadowed so that it stands out
on any band. The output is real, copied from Lemano's documentation and
trimmed with `...`; never invented or edited. Lines keep Lemano's
markers: `~` changed, `+` added, `-` removed. Commands can be copied
with one click. On a phone a terminal scrolls sideways rather than
wrapping.

## Never

Placeholder frames, badges above the headline, rows of numbers, logos of
other companies, testimonials, fade-in effects, emoji, numbers that were
not measured, and claims the code does not make true.
