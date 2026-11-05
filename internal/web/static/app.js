// Графики: параметры приходят JSON-ом в data-option, график создаётся после каждой подстановки HTMX.
(function () {
  "use strict";
  var dark = window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches;

  function init(root) {
    root.querySelectorAll(".chart[data-option]").forEach(function (el) {
      if (el.dataset.ready) {
        return;
      }
      el.dataset.ready = "1";
      var option = JSON.parse(el.dataset.option);
      option.backgroundColor = "transparent";
      var chart = echarts.init(el, dark ? "dark" : null);
      chart.setOption(option);
      new ResizeObserver(function () { chart.resize(); }).observe(el);
    });
  }

  document.addEventListener("htmx:load", function (e) { init(e.detail.elt); });
})();
