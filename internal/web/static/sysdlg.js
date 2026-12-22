// Systems page: a click on a container, VM, LXC or host opens its details in a popup over the page
// instead of unfolding the row. The popup shows what the row's drawer holds (state, numbers, pending
// updates, recent activity, actions), so nothing is loaded again. Without JavaScript the row unfolds as before.
(function () {
  'use strict';
  var list = document.querySelector('.syslist');
  if (!list || typeof HTMLDialogElement === 'undefined') return;
  var dlg = document.createElement('dialog');
  dlg.className = 'modal wide sysdlg';
  dlg.setAttribute('aria-labelledby', 'sysdlg-title');
  dlg.innerHTML = '<header><h3 id="sysdlg-title"></h3><button type="button" class="icon" aria-label="Close">×</button></header><div class="pad sysdlg-body"></div>';
  document.body.appendChild(dlg);
  var title = dlg.querySelector('h3'), body = dlg.querySelector('.sysdlg-body'), opener = null;
  function close() { if (dlg.open) dlg.close(); }
  dlg.querySelector('button.icon').addEventListener('click', close);
  dlg.addEventListener('click', function (e) { if (e.target === dlg) close(); });
  dlg.addEventListener('close', function () { body.textContent = ''; if (opener && document.contains(opener)) opener.focus(); opener = null; });

  function open(summary, kind) {
    var det = summary.parentNode;
    var src = det.matches('.hostgroup') ? det.querySelector('.hostdetail .sysx') : det.querySelector('.sysx');
    if (!src) return false;
    var nm = summary.querySelector('.nmt');
    title.textContent = nm ? nm.textContent : 'Details';
    body.textContent = '';
    body.appendChild(src.cloneNode(true));
    opener = summary;
    dlg.showModal();
    return true;
  }
  list.addEventListener('click', function (e) {
    var t = e.target;
    if (!t.closest || t.closest('a, button, form, .rowmenu, input, select, label')) return;
    var summary = t.closest('summary');
    if (!summary || !list.contains(summary)) return;
    var det = summary.parentNode;
    if (det.matches('.hostgroup') && !t.closest('.nm')) return; // the rest of a host line still folds its containers
    if (det.matches('.hostdetail')) return;
    if (open(summary)) e.preventDefault();
  });
  list.addEventListener('keydown', function (e) {
    if ((e.key === 'Enter' || e.key === ' ') && e.target.matches && e.target.matches('summary')) {
      var det = e.target.parentNode;
      if (det.matches('.hostgroup') || det.matches('.hostdetail')) return;
      if (open(e.target)) e.preventDefault();
    }
  });
})();
