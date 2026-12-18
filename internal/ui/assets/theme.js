/*
 * Copyright 2026 BitWise Media Group Ltd
 * SPDX-License-Identifier: MIT
 *
 * Dark or light. Runs in <head>, before paint: a choice saved by the header's
 * toggle wins, otherwise the OS decides (style.css's light-dark()).
 */
(function () {
  var root = document.documentElement;
  try {
    var saved = localStorage.getItem("tldr-theme");
    if (saved === "light" || saved === "dark") root.dataset.theme = saved;
  } catch (e) {}
  document.addEventListener("click", function (e) {
    if (!e.target.closest("[data-theme-toggle]")) return;
    var dark = root.dataset.theme
      ? root.dataset.theme === "dark"
      : matchMedia("(prefers-color-scheme: dark)").matches;
    root.dataset.theme = dark ? "light" : "dark";
    try {
      localStorage.setItem("tldr-theme", root.dataset.theme);
    } catch (e) {}
  });
})();
