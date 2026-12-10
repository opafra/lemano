// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: Apache-2.0

// Page analytics: PostHog without cookies or anything
// stored in the browser, no recordings and no surveys. Clicks are captured
// by the library; a copied command is captured here with its text, so that
// the commands people take away can be counted, and so is a page kept in
// view for 15 seconds.
(function () {
  var ph = window.posthog;
  if (!ph || typeof ph.init !== "function") return;
  ph.init({{ site.Params.analytics.key | jsonify }}, {
    api_host: {{ site.Params.analytics.host | jsonify }},
    ui_host: "https://eu.posthog.com",
    defaults: "2026-08-30",
    cookieless_mode: "always",
    person_profiles: "never",
    disable_session_recording: true,
    disable_surveys: true,
  });
  document.addEventListener("click", function (e) {
    var button = e.target.closest && e.target.closest(".lm-copy, .hextra-code-copy-btn");
    if (!button) return;
    var command = button.getAttribute("data-copy");
    if (!command) {
      var block = button.closest(".hextra-code-block");
      var code = block && block.querySelector("pre code");
      command = code ? code.textContent : "";
    }
    ph.capture("command copied", { command: command.trim().slice(0, 300) });
  });
  // A page that stays in view for 15 seconds is counted once, as soon as it
  // happens: the page leave event is sent only when the page is hidden,
  // which browsers often skip when a tab is closed or a phone switches app.
  // Time with the page hidden does not count.
  var remaining = 15000, started = 0, timer = 0, sent = false;
  function resume() {
    if (sent || timer || document.visibilityState !== "visible") return;
    started = Date.now();
    timer = setTimeout(function () {
      sent = true;
      timer = 0;
      ph.capture("page engaged", { seconds: 15 }, { send_instantly: true });
    }, remaining);
  }
  function pause() {
    if (!timer) return;
    clearTimeout(timer);
    timer = 0;
    remaining -= Date.now() - started;
  }
  document.addEventListener("visibilitychange", function () {
    if (document.visibilityState === "visible") resume();
    else pause();
  });
  resume();
})();
