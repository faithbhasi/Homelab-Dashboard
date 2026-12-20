// Live job log: appends lines as the server sends them. The page is never reloaded.
(function () {
  var pre = document.getElementById('joblog');
  if (!pre || !pre.dataset.stream || !window.EventSource) return;
  var pill = document.getElementById(pre.dataset.pill || '');
  var status = document.getElementById('logstatus');
  var chip = document.getElementById('jumplatest');
  var none = document.getElementById('lognone');
  var atBottom = function () { return pre.scrollHeight - pre.scrollTop - pre.clientHeight < 24; };
  var say = function (t) { if (status) status.textContent = t; };
  pre.scrollTop = pre.scrollHeight;
  var es = new EventSource(pre.dataset.stream);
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
  es.addEventListener('end', function () { es.close(); say(''); if (chip) chip.hidden = true; });
  if (chip) chip.addEventListener('click', function () { pre.scrollTop = pre.scrollHeight; chip.hidden = true; });
  pre.addEventListener('scroll', function () { if (chip && atBottom()) chip.hidden = true; });
})();
