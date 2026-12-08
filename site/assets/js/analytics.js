// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: Apache-2.0

// Page analytics: PostHog without cookies or anything
// stored in the browser, no recordings and no surveys. Clicks are captured
// by the library; a copied command is captured here with its text, so that
// the commands people take away can be counted.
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
})();
