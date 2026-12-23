// Keeps a page that shows running or live things up to date without ever reloading it. The server tells us when
// something changed (/live/events); we fetch the same page again and swap in only the parts that are different, so
// nothing flashes, the scroll position stays and what you are typing is left alone. Without JavaScript the page
// falls back to a meta refresh inside <noscript>.
(function () {
  if (!window.EventSource || !window.fetch) return;
  var main = document.getElementById('live');
  var every = 60000;
  function pace() { every = ((main && parseInt(main.dataset.every, 10)) || 60) * 1000; }
  pace();
  var busy = false, again = false, timer = null;

  function untouchable(node) {
    // a part is left as it is while someone is working in it
    var a = document.activeElement;
    if (a && node.contains(a) && /^(INPUT|TEXTAREA|SELECT)$/.test(a.tagName)) return true;
    if (node.querySelector('input[type=search]:not(:placeholder-shown), [popover]:popover-open, dialog[open], .app.dragging, .app.lifted, .app.show')) return true;
    if (node.querySelector('pre.joblog[data-stream]')) return true; // a log that is still streaming
    return false;
  }
  function keepOpen(oldNode, newNode) {
    var o = oldNode.querySelectorAll('details'), n = newNode.querySelectorAll('details');
    if (o.length !== n.length) return;
    o.forEach(function (d, i) { if (d.open) n[i].open = true; else n[i].open = false; });
  }
  function swapChildren(oldRoot, newRoot) {
    var o = Array.prototype.slice.call(oldRoot.children), n = Array.prototype.slice.call(newRoot.children);
    if (o.length !== n.length) { if (!untouchable(oldRoot)) { oldRoot.replaceChildren.apply(oldRoot, n.map(function (x) { return document.importNode(x, true); })); } return; }
    o.forEach(function (node, i) {
      if (node.outerHTML === n[i].outerHTML || untouchable(node)) return;
      keepOpen(node, n[i]);
      node.replaceWith(document.importNode(n[i], true));
    });
  }
  function apply(doc) {
    var next = doc.getElementById('live');
    if (!next) { return false; }
    swapChildren(main, next);
    var rail = document.querySelector('.rail nav[aria-label=Main]'), nrail = doc.querySelector('.rail nav[aria-label=Main]');
    if (rail && nrail && rail.outerHTML !== nrail.outerHTML) rail.replaceWith(document.importNode(nrail, true));
    var act = document.getElementById('pageact'), nact = doc.getElementById('pageact');
    if (act && nact && act.innerHTML !== nact.innerHTML && !untouchable(act)) act.replaceWith(document.importNode(nact, true));
    main.dataset.every = next.dataset.every || main.dataset.every;
    pace();
    document.dispatchEvent(new Event('lh:swap'));
    return true;
  }
  function update() {
    if (!main || !document.contains(main)) return Promise.resolve(); // this tab shows nothing that changes by itself
    if (document.hidden) { again = true; return Promise.resolve(); }
    if (busy) { again = true; return Promise.resolve(); }
    busy = true;
    var mine = main;
    return fetch(location.pathname + location.search, { credentials: 'same-origin', headers: { 'X-Live': '1' } })
      .then(function (r) { if (!r.ok || r.redirected) throw new Error('page gone'); return r.text(); })
      .then(function (html) { if (mine === main) apply(new DOMParser().parseFromString(html, 'text/html')); })
      .catch(function () { /* offline or signed out: leave the page as it is */ })
      .then(function () { busy = false; if (again) { again = false; setTimeout(update, 300); } });
  }
  function schedule() { clearTimeout(timer); timer = setTimeout(function () { update().then(schedule); }, every); }

  var es = new EventSource('/live/events');
  es.addEventListener('change', function () { update(); });
  document.addEventListener('lh:update', function () { update(); });
  document.addEventListener('lh:jobend', function () { update(); });
  document.addEventListener('visibilitychange', function () { if (!document.hidden) update(); });
  // another tab was opened: follow its content, if it has any that changes
  document.addEventListener('lh:page', function () { main = document.getElementById('live'); pace(); schedule(); });
  schedule();

  // "Check now" and the like: send the form in the background, show the animation at once, never navigate.
  document.addEventListener('submit', function (e) {
    var f = e.target;
    if (!f.matches || !f.matches('form[data-live-form]')) return;
    e.preventDefault();
    var b = f.querySelector('button');
    if (b) { b.disabled = true; b.dataset.label = b.textContent; b.innerHTML = '<i class="spin" aria-hidden="true"></i> Checking…'; }
    fetch(f.action, { method: 'POST', body: new URLSearchParams(new FormData(f)), credentials: 'same-origin' })
      .then(function () { return update(); })
      .catch(function () { f.submit(); }); // if the request could not be made, do it the plain way
  });
})();
