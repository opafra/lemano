# Design of the website

The home page shows Lemano the way it is used: in a terminal. The
documentation pages keep the theme's own design, with Lemano's mark and
accent colour only.

## Mark and wordmark (temporary)

`static/images/lemano-mark.svg`: three bars stacked, the newest
generation on top at full strength and the older ones fainter. One colour
(`#2e9e6c`), no gradient, readable at 16 px; it is also the favicon. The
wordmark is "lemano" in lowercase, bold, set in the theme's font. Both
are temporary until a designer makes the real ones.

They appear in the navigation, the footer, the favicon and above the home
page's main heading.

## Colour

| Token | Light | Dark | Use |
|---|---|---|---|
| `--night` | `#0f2219` | `#0f2219` | the hero, the Ansible band and the closing band |
| `--band-1` | `#ffffff` | `#111312` | light bands |
| `--band-2` | `#f1f5f3` | `#1a1d1b` | alternate light bands |
| `--ink` / `--ink-2` | `#111816` / `#44514b` | `#e9efeb` / `#a5b4ad` | text |
| `--green` | `#1f7a52` | `#4fd18f` | links on light bands |
| `--green-hi` | `#4fd18f` | `#4fd18f` | the main action and links on dark bands |
| `--term` | `#070c0a` | `#070c0a` | terminal background |

In terminals: prompt and added lines `#6fdc9e`, changed `#f2bb5c`,
removed `#ff8f80`, dim `#8a9a92`, text `#e3ebe6`. The documentation uses
the theme's palette with the primary hue set to green (153°).

No gradients, glows, glass or purple.

## Type

IBM Plex Sans for the home page's text and headings, IBM Plex Mono for
its terminals, both from `static/fonts/` under the SIL Open Font License
1.1. The documentation keeps the theme's fonts. Nothing is loaded from
another server.

## Structure of the home page

Full-width bands, alternating dark and light:

1. Dark hero: the mark, a short headline, one line, a main action and a
   distinct second one, and one large centred terminal, wide enough that
   no line is cut.
2. Each problem in its own band: a heading that starts with a verb, two
   or three lines, and a real terminal beside it, sides alternating. A
   terminal with long lines gets the full width under its text.
3. Install steps, each beside its terminal.
4. A short list of questions that open in place.
5. A dark closing band with one action.

## The terminal

A dark panel with a title bar naming what runs, the prompt, the command
and its output. The output is real, copied from Lemano's documentation
and trimmed with `...` where lines are left out; never invented or edited.
Lines keep Lemano's markers: `~` changed, `+` added, `-` removed.
Commands can be copied with one click. On a phone a terminal scrolls
sideways rather than wrapping.

## Never

Placeholder frames, badges above the main heading, rows of numbers,
logos of other companies, testimonials, fade-in effects, emoji, numbers
that were not measured, and claims the code does not make true.
