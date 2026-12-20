// Overview helpers, all optional: without script the Find box still works as a normal search form.
//  - typing in the filter box hides apps and bookmarks that do not match, as you type
//  - "/" focuses the filter box, Ctrl or Cmd with K opens the jump menu
// No requests are made and nothing is stored.
(function () {
  var f = document.getElementById('appfilter');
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
  var auto = document.querySelectorAll('form[data-autosubmit] select');
  for (var k = 0; k < auto.length; k++) {
    auto[k].addEventListener('change', function () { this.form.requestSubmit ? this.form.requestSubmit() : this.form.submit(); });
  }
  if (f) {
    f.addEventListener('input', apply);
    apply();
  }
  document.addEventListener('keydown', function (e) {
    var t = e.target, typing = t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA' || t.tagName === 'SELECT' || t.isContentEditable);
    if ((e.ctrlKey || e.metaKey) && e.key && e.key.toLowerCase() === 'k') {
      var j = document.getElementById('jump');
      if (j && j.showPopover) {
        e.preventDefault();
        j.showPopover();
        var i = j.querySelector('input');
        if (i) i.focus();
      }
    } else if (e.key === '/' && !typing && f) {
      e.preventDefault();
      f.focus();
    }
  });
})();
