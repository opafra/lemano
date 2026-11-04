# Design of the website

Lemano keeps a record of servers. The site looks like a record: paper,
ink, ruled lines, and the terminal where the record is read. The home page
follows this file; the documentation pages keep the theme's own design.

## Colour

Two colours carry meaning, as they do in Lemano's output: green for what
is in sync or verified, amber for what changed. Nothing else is coloured.

| Token | Light | Dark | Use |
|---|---|---|---|
| `--paper` | `#f6f3ec` | `#101315` | page background |
| `--ink` | `#17191c` | `#ebe7de` | headings and body text |
| `--ink-2` | `#474c53` | `#a9adb2` | secondary text (7:1 or more on paper) |
| `--rule` | `#d8d2c4` | `#2b3035` | ruled lines between sections |
| `--green` | `#1c6a4e` | `#7ccfa4` | links, the main action, "verified" |
| `--term` | `#15191d` | `#181d21` | terminal background |
| `--term-ink` | `#e4e0d6` | `#e4e0d6` | terminal text |

In the terminal: prompt and added lines `#8fd1a6`, changed lines
`#e8b562`, removed lines `#f0907f`, comments and dim output `#949ba3`.
Every text colour has a contrast of 4.5:1 or more on its background.

No gradients, glows, glass or shadows. No purple.

## Type

- **IBM Plex Sans** for text and headings: 400 for text, 600 for
  headings, 700 for the main heading. Text at 17 px with a line height of
  1.6.
- **IBM Plex Mono** for terminals, commands and file names.
- Both are served from `static/fonts/` under the SIL Open Font License
  1.1 (the licence files are beside them). Nothing is loaded from another
  server.
- Headings are short and start with a verb. No labels in capitals above
  headings, no italic accent words.

## Spacing

A 4 px base: 4, 8, 12, 16, 24, 32, 48, 72, 112. Sections are 112 px apart
on a wide screen and 72 px on a phone. The text column is at most 36
characters wide in a two-column row and 60 elsewhere.

## The one layout primitive: the terminal

Every claim on the home page is shown by a terminal: a dark panel with a
title bar naming what runs, the prompt, the command and its output.

- The output is real: copied from Lemano's documentation, which records
  real runs, and trimmed with `...` where lines are left out. Never
  invented, never edited to look better.
- Lines keep Lemano's own markers: `~` changed (amber), `+` added
  (green), `-` removed (red).
- Commands can be copied with one click; the prompt and output are not
  copied.
- Text sits on one side of the terminal and the sides alternate down the
  page. On a phone the terminal comes after its text, full width, and
  scrolls sideways rather than wrapping.

## Never

Placeholder frames, badges above the main heading, rows of numbers,
logos, testimonials, icon cards, coloured borders on blocks, borders
around every block, fade-in effects, emoji, numbers that were not
measured, and claims the code does not make true.
