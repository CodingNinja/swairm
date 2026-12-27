// swairm website: copy buttons, install tabs, the feature showcase, the header menu, the What's new page and the screenshot lightbox.
(function () {
  'use strict';
  var reduce = window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches;

  // Copy buttons.
  document.querySelectorAll('.copy').forEach(function (b) {
    b.addEventListener('click', function () {
      var text = document.getElementById(b.dataset.for).textContent;
      navigator.clipboard.writeText(text).then(function () {
        b.textContent = 'Copied'; b.classList.add('done');
        setTimeout(function () { b.textContent = 'Copy'; b.classList.remove('done'); }, 1600);
      });
    });
  });

  // Tabs: ARIA tablist with arrow keys. onShow(i) runs after a tab is shown.
  function tabs(list, panels, onShow) {
    var ts = Array.prototype.slice.call(list.querySelectorAll('[role="tab"]'));
    function show(i, focus) {
      i = (i + ts.length) % ts.length;
      ts.forEach(function (t, n) {
        t.setAttribute('aria-selected', n === i ? 'true' : 'false');
        t.tabIndex = n === i ? 0 : -1;
      });
      panels.forEach(function (p, n) { p.hidden = n !== i; });
      if (focus) ts[i].focus({ preventScroll: true });
      if (onShow) onShow(i, ts[i]);
      return i;
    }
    var cur = 0;
    ts.forEach(function (t, n) {
      t.addEventListener('click', function () { cur = show(n, false); });
      t.addEventListener('keydown', function (e) {
        var k = e.key, to = null;
        if (k === 'ArrowRight' || k === 'ArrowDown') to = cur + 1;
        if (k === 'ArrowLeft' || k === 'ArrowUp') to = cur - 1;
        if (k === 'Home') to = 0;
        if (k === 'End') to = ts.length - 1;
        if (to !== null) { e.preventDefault(); cur = show(to, true); }
      });
    });
    cur = show(0, false);
    return { go: function (d) { cur = show(cur + d, false); }, at: function (i) { cur = show(i, false); }, count: ts.length, tabs: ts };
  }

  // Install: macOS package or Go. Each tab set picks its own.
  document.querySelectorAll('[data-tabs]').forEach(function (root) {
    var list = root.querySelector('[role="tablist"]');
    var panels = Array.prototype.slice.call(root.querySelectorAll('[role="tabpanel"]'));
    tabs(list, panels);
  });

  // The feature showcase: tabs, arrows, dots, swipe, and #feature-<slug> links.
  document.querySelectorAll('[data-carousel]').forEach(function (root) {
    root.classList.add('js');
    var list = root.querySelector('[role="tablist"]');
    var panels = Array.prototype.slice.call(root.querySelectorAll('[role="tabpanel"]'));
    var dots = Array.prototype.slice.call(root.querySelectorAll('.dots i'));
    var t = tabs(list, panels, function (i, tab) {
      dots.forEach(function (d, n) { d.classList.toggle('on', n === i); });
      var left = tab.offsetLeft - (list.clientWidth - tab.offsetWidth) / 2;
      list.scrollTo({ left: left, behavior: reduce ? 'auto' : 'smooth' });
    });
    root.querySelector('.prev').addEventListener('click', function () { t.go(-1); });
    root.querySelector('.next').addEventListener('click', function () { t.go(1); });
    var x0 = null;
    var area = root.querySelector('.panels');
    area.addEventListener('touchstart', function (e) { x0 = e.touches[0].clientX; }, { passive: true });
    area.addEventListener('touchend', function (e) {
      if (x0 === null) return;
      var dx = e.changedTouches[0].clientX - x0; x0 = null;
      if (Math.abs(dx) > 50) t.go(dx < 0 ? 1 : -1);
    });
    var m = location.hash.match(/^#feature-(.+)$/);
    if (m) t.tabs.forEach(function (tab, n) { if (tab.id === 'tab-' + m[1]) t.at(n); });
  });

  // The Features menu closes on a click outside it or Esc.
  document.querySelectorAll('details.menu').forEach(function (d) {
    document.addEventListener('click', function (e) { if (d.open && !d.contains(e.target)) d.open = false; });
    document.addEventListener('keydown', function (e) { if (e.key === 'Escape' && d.open) { d.open = false; d.querySelector('summary').focus(); } });
  });

  // What's new: the release chips follow the scroll, and the area filter shows one area's news.
  (function () {
    var chips = Array.prototype.slice.call(document.querySelectorAll('.vchips a'));
    if (!chips.length) return;
    var rels = Array.prototype.slice.call(document.querySelectorAll('section.rel'));
    var sel = document.getElementById('wn-area'), note = document.getElementById('wn-note');
    function mark(id) {
      chips.forEach(function (c) {
        var on = c.getAttribute('href') === '#' + id;
        c.classList.toggle('on', on);
        if (on) { var box = c.parentNode; box.scrollTo({ left: c.offsetLeft - box.clientWidth / 2 + c.offsetWidth / 2, behavior: reduce ? 'auto' : 'smooth' }); }
      });
    }
    if ('IntersectionObserver' in window) {
      var io = new IntersectionObserver(function (es) {
        es.forEach(function (e) { if (e.isIntersecting) mark(e.target.id); });
      }, { rootMargin: '-30% 0px -60% 0px' });
      rels.forEach(function (r) { io.observe(r); });
    }
    function filter(area) {
      var shown = 0, inRel = 0;
      rels.forEach(function (r, n) {
        var any = false;
        r.querySelectorAll('.nf').forEach(function (f) {
          var hide = !!area && f.dataset.area !== area;
          f.hidden = hide; if (!hide) { any = true; shown++; }
        });
        r.querySelectorAll('.nfgrid').forEach(function (g) { g.hidden = !g.querySelector('.nf:not([hidden])'); });
        r.querySelectorAll('.also').forEach(function (a) { a.hidden = !!area; });
        r.hidden = !any; chips[n].hidden = !any;
        if (any) inRel++;
      });
      if (!area) { note.hidden = true; return; }
      var name = sel.options[sel.selectedIndex].text;
      note.textContent = shown + (shown === 1 ? ' new thing' : ' new things') + ' in ' + name + ', across ' + inRel + (inRel === 1 ? ' release. ' : ' releases. ');
      var b = document.createElement('button'); b.type = 'button'; b.textContent = 'Show everything';
      b.addEventListener('click', function () { sel.value = ''; go(''); });
      note.appendChild(b); note.hidden = false;
    }
    function go(area) {
      filter(area);
      var u = new URL(location.href);
      if (area) u.searchParams.set('area', area); else u.searchParams.delete('area');
      history.replaceState(null, '', u);
    }
    sel.addEventListener('change', function () { go(sel.value); window.scrollTo({ top: document.querySelector('.vbar').offsetTop - 62, behavior: 'auto' }); });
    var want = new URLSearchParams(location.search).get('area');
    if (want && sel.querySelector('option[value="' + want.replace(/[^a-z]/g, '') + '"]')) { sel.value = want; filter(want); }
  })();

  // Lightbox for every screenshot.
  var lb = document.querySelector('dialog.lb');
  if (!lb || !lb.showModal) return;
  var links = Array.prototype.slice.call(document.querySelectorAll('a.zoom'));
  var big = document.createElement('img'), cap = lb.querySelector('p'), i = 0;
  function visible() { return links.filter(function (a) { return a.offsetParent !== null; }); }
  var shown = links;
  function open(n) {
    i = (n + shown.length) % shown.length;
    var a = shown[i], img = a.querySelector('img');
    if (!big.parentNode) lb.insertBefore(big, cap);
    big.src = img.currentSrc || a.href;
    big.alt = img.alt;
    cap.textContent = a.dataset.caption || img.alt;
  }
  links.forEach(function (a) {
    a.addEventListener('click', function (e) {
      if (e.metaKey || e.ctrlKey || e.shiftKey || e.button) return;
      e.preventDefault();
      shown = visible();
      open(shown.indexOf(a)); lb.showModal();
    });
  });
  lb.querySelector('.x').addEventListener('click', function () { lb.close(); });
  lb.querySelector('.prev').addEventListener('click', function () { open(i - 1); });
  lb.querySelector('.next').addEventListener('click', function () { open(i + 1); });
  lb.addEventListener('click', function (e) { if (e.target === lb) lb.close(); });
  lb.addEventListener('keydown', function (e) {
    if (e.key === 'ArrowLeft') open(i - 1);
    if (e.key === 'ArrowRight') open(i + 1);
  });
  lb.addEventListener('close', function () { if (shown[i]) shown[i].focus(); });
})();
