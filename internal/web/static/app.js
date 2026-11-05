// Графики: параметры приходят JSON-ом в data-option, график создаётся после каждой подстановки HTMX.
(function () {
  "use strict";
  var dark = window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches;

  function init(root) {
    root.querySelectorAll(".chart[data-option]").forEach(function (el) {
      if (echarts.getInstanceByDom(el)) {
        return;
      }
      // Снимок истории HTMX («назад») хранит разметку старого графика без самого графика.
      el.innerHTML = "";
      el.removeAttribute("_echarts_instance_");
      var option = JSON.parse(el.dataset.option);
      option.backgroundColor = "transparent";
      var chart = echarts.init(el, dark ? "dark" : null);
      chart.setOption(option);
      el._resize = new ResizeObserver(function () { chart.resize(); });
      el._resize.observe(el);
    });
  }

  // HTMX убирает блок при каждой подстановке; без этого графики и наблюдатели копятся в памяти.
  function dispose(el) {
    if (el._resize) {
      el._resize.disconnect();
      el._resize = null;
    }
    echarts.dispose(el);
  }

  document.addEventListener("htmx:load", function (e) { init(e.detail.elt); });
  document.addEventListener("htmx:beforeCleanupElement", function (e) {
    var el = e.detail.elt || e.target;
    if (el.classList && el.classList.contains("chart")) {
      dispose(el);
    }
  });
})();
