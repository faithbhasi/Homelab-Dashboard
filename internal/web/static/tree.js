// Folds the branches of the systems table. What is folded is remembered in this browser. Without JavaScript
// every row shows.
(function () {
  'use strict';
  var KEY = 'lh_folded', folded = {};
  try { folded = JSON.parse(localStorage.getItem(KEY)) || {}; } catch (e) { /* private window: not remembered */ }
  function draw() {
    var hide = 99;
    document.querySelectorAll('.systbl.tree tbody tr').forEach(function (tr) {
      var d = +tr.dataset.depth, b = tr.querySelector('button.tw');
      tr.hidden = d > hide;
      if (d <= hide) hide = 99;
      if (!b) return;
      b.hidden = false;
      var shut = !!folded[tr.dataset.key];
      b.setAttribute('aria-expanded', String(!shut));
      if (shut && d < hide) hide = d;
    });
  }
  document.addEventListener('click', function (e) {
    var b = e.target.closest && e.target.closest('.systbl button.tw');
    if (!b) return;
    var k = b.closest('tr').dataset.key;
    if (folded[k]) delete folded[k]; else folded[k] = 1;
    try { localStorage.setItem(KEY, JSON.stringify(folded)); } catch (x) { /* as above */ }
    draw();
  });
  document.addEventListener('lh:page', draw);
  document.addEventListener('lh:swap', draw);
  draw();
})();
