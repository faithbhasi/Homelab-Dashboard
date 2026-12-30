// Live job log: appends lines as the server sends them. The page is never reloaded.
// window.LH.livelog(root) starts every log under root that has a data-stream address (the job page does it for
// itself at load; the Update dialog calls it for the part it has just opened).
(function () {
  var LH = (window.LH = window.LH || {});
  var open = []; // one log at a time: jobs run one after another, and a browser keeps only six connections to a server
  function start(pre, root) {
    pre.dataset.started = '1';
    var wrap = pre.closest('.logwrap') || pre.parentNode;
    var pill = document.getElementById(pre.dataset.pill || '');
    var status = document.getElementById(pre.dataset.status || '');
    var chip = wrap.querySelector('.jumplatest');
    var none = wrap.parentNode.querySelector('.lognone');
    var atBottom = function () { return pre.scrollHeight - pre.scrollTop - pre.clientHeight < 24; };
    var say = function (t) { if (status) status.textContent = t; };
    pre.scrollTop = pre.scrollHeight;
    var es = new EventSource(pre.dataset.stream), entry = { pre: pre, es: es };
    open.push(entry);
    es.addEventListener('open', function () { say('(live)'); });
    es.addEventListener('error', function () { say('Reconnecting…'); });
    es.addEventListener('log', function (e) {
      var d = JSON.parse(e.data), stick = atBottom();
      var span = document.createElement('span');
      span.className = 'l-' + d.l;
      span.textContent = d.t + ' ' + d.line + '\n'; // textContent only: log lines are untrusted text
      pre.appendChild(span);
      if (none) { none.remove(); none = null; }
      if (stick) pre.scrollTop = pre.scrollHeight; else if (chip) chip.hidden = false;
    });
    es.addEventListener('state', function (e) {
      var d = JSON.parse(e.data);
      if (pill) { pill.textContent = d.state; pill.className = 'pill ' + d.pill; }
      say(d.live ? '(live)' : '');
    });
    es.addEventListener('end', function () {
      es.close(); open.splice(open.indexOf(entry), 1); say(''); if (chip) chip.hidden = true;
      delete pre.dataset.stream; // from now on the page may be swapped for its finished version
      pre.dispatchEvent(new CustomEvent('lh:jobend', { bubbles: true }));
      LH.livelog(root); // the next one
    });
    if (chip) chip.addEventListener('click', function () { pre.scrollTop = pre.scrollHeight; chip.hidden = true; });
    pre.addEventListener('scroll', function () { if (chip && atBottom()) chip.hidden = true; });
  }
  LH.livelog = function (root) {
    open = open.filter(function (o) { if (!o.pre.isConnected) o.es.close(); return o.pre.isConnected; });
    root = root || document;
    var next = root.querySelector('pre.joblog[data-stream]:not([data-started])');
    if (next && window.EventSource && !open.some(function (o) { return root.contains(o.pre); })) start(next, root);
  };
  LH.livelog(document);
})();
