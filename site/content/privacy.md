---
title: Privacy
description: What lemano.dev counts about its visits, and what the Lemano program sends anywhere (nothing).
outputs: [html, markdown]
---

## The website

lemano.dev counts its visits with [PostHog](https://posthog.com), in
PostHog's EU region, without cookies: nothing is stored in your browser,
and no visitor is identified or followed from one day to the next.

For each visit it records the pages viewed, the links and buttons clicked,
how far a page is scrolled, the site that linked to it, and the commands
copied from the page. Your IP address is removed before an event is
stored. Sessions are not recorded.

These numbers show which pages help and where people stop, so that the
pages can be made better.

## The Lemano program

Lemano sends nothing about you or your servers anywhere: it has no
telemetry. It connects only to the servers you name, over SSH, and keeps
what it reads in a store on your machine. The install script downloads
the release from GitHub, and lets cosign check its signature when cosign
is installed.
