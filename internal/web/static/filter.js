// Overview helpers, all optional: without script the Find box still works as a normal search form.
//  - typing in the filter box hides apps and bookmarks that do not match, as you type
//  - "/" focuses the filter box, Ctrl or Cmd with K opens the jump menu
// No requests are made and nothing is stored.
(function () {
  var f = null;
  function apply() {
    var q = f.value.trim().toLowerCase();
    var items = document.querySelectorAll('.app[data-name], .bm li[data-name]');
    for (var i = 0; i < items.length; i++) {
      items[i].hidden = q !== '' && items[i].getAttribute('data-name').toLowerCase().indexOf(q) < 0;
    }
    var boxes = document.querySelectorAll('.bm');
    for (var b = 0; b < boxes.length; b++) {
      boxes[b].hidden = q !== '' && !boxes[b].querySelector('li:not([hidden])');
    }
    var groups = document.querySelectorAll('.agroup');
    for (var g = 0; g < groups.length; g++) {
      groups[g].hidden = q !== '' && !groups[g].querySelector('.app:not([hidden]), .bm:not([hidden])');
    }
  }
  // Filter selects on the Automation page submit as soon as they change; without script the Apply button shows.
  document.addEventListener('change', function (e) {
    if (e.target.matches('form[data-autosubmit] select')) e.target.form.requestSubmit();
  });
  function page() {
    f = document.getElementById('appfilter');
    if (f) { f.addEventListener('input', apply); apply(); }
  }
  document.addEventListener('lh:page', page);
  page();
  document.addEventListener('keydown', function (e) {
    var t = e.target, typing = t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA' || t.tagName === 'SELECT' || t.isContentEditable);
    if ((e.ctrlKey || e.metaKey) && e.key && e.key.toLowerCase() === 'k') {
      var j = document.getElementById('jump');
      if (j && j.showPopover) {
        e.preventDefault();
        j.showPopover(); // dropmenu.js puts it under the search box and the cursor in it
      }
    } else if (e.key === '/' && !typing && f) {
      e.preventDefault();
      f.focus();
    }
  });
})();

// Command palette and shortcuts, all optional. In the jump menu, typing narrows the list of pages, systems and
// saved views as you type, and Enter opens the first one left (with nothing left, Enter searches the apps as before).
// "g" then a letter goes to a page, "?" lists the shortcuts. Nothing is stored and no request is made.
(function () {
  var j = document.getElementById('jump');
  if (j) {
    var input = j.querySelector('input');
    var links = j.querySelectorAll('nav a');
    var first = function () {
      for (var i = 0; i < links.length; i++) if (!links[i].hidden) return links[i];
      return null;
    };
    if (input) {
      input.addEventListener('input', function () {
        var q = input.value.trim().toLowerCase();
        for (var i = 0; i < links.length; i++) {
          links[i].hidden = q !== '' && links[i].textContent.toLowerCase().indexOf(q) < 0;
        }
        var navs = j.querySelectorAll('nav');
        for (var n = 0; n < navs.length; n++) navs[n].hidden = q !== '' && !navs[n].querySelector('a:not([hidden])');
      });
      input.addEventListener('keydown', function (e) {
        if (e.key === 'Enter' && input.value.trim() !== '') {
          var a = first();
          if (a) { e.preventDefault(); a.click(); }
        }
      });
    }
  }
  var pending = false, timer = null;
  var go = { o: '/', s: '/systems', a: '/automation', j: '/automation?view=jobs', t: '/settings' };
  document.addEventListener('keydown', function (e) {
    var t = e.target, typing = t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA' || t.tagName === 'SELECT' || t.isContentEditable);
    if (typing || e.ctrlKey || e.metaKey || e.altKey) return;
    if (pending) {
      pending = false;
      clearTimeout(timer);
      if (go[e.key]) {
        e.preventDefault();
        var a = document.querySelector('.rail a[href="' + go[e.key] + '"]');
        if (a) a.click(); else window.location.href = go[e.key];
      }
      return;
    }
    if (e.key === 'g') {
      pending = true;
      timer = setTimeout(function () { pending = false; }, 1200);
    } else if (e.key === '?') {
      var k = document.getElementById('keys');
      if (k && k.showPopover) { e.preventDefault(); k.showPopover(); }
    }
  });
})();
