// The audit log: a day, week or month is fetched the first time it is opened. Without this, each has a link.
document.addEventListener('toggle', function (e) {
  var d = e.target, u = d.dataset && d.dataset.part;
  if (!u || !d.open) return;
  var box = d.querySelector('.ain');
  delete d.dataset.part;
  box.textContent = 'Loading…';
  fetch(u, { credentials: 'same-origin' }).then(function (r) { return r.text(); }).then(function (t) {
    var p = new DOMParser().parseFromString(t, 'text/html').getElementById('auditpart');
    if (!p) { location.reload(); return; } // signed out
    box.replaceChildren.apply(box, Array.prototype.map.call(p.childNodes, function (n) { return document.importNode(n, true); }));
  }).catch(function () { d.dataset.part = u; d.open = false; box.textContent = ''; if (window.LH && LH.toast) LH.toast('Could not reach Lighthouse.', true); });
}, true);
