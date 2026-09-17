/* light-web 前端脚本 · 经典脚本,无依赖、无全局污染
   筛选 / 播放器 / 灯箱 / 阅读器字号 / 目录定位。缺元素即静默跳过。 */
(function () {
  'use strict';

  var doc = document;

  function $(sel) { return doc.querySelector(sel); }

  function $$(sel, root) {
    return Array.prototype.slice.call((root || doc).querySelectorAll(sel));
  }

  /* ---------- 1) 名称 / 文件夹筛选 ---------- */

  function initFilter() {
    var filterEl = $('#filter');
    var folderEl = $('#folder');
    var listEl = $('#list');
    var gridEl = $('#grid');
    var noneEl = $('#none');
    var countEl = $('#fcount');
    if (!listEl && !gridEl) return;

    function apply() {
      var q = filterEl ? String(filterEl.value || '').trim().toLowerCase() : '';
      var folder = folderEl ? String(folderEl.value || '') : '';
      var items = (listEl ? $$('.row', listEl) : []).concat(gridEl ? $$('.thumb', gridEl) : []);
      var visible = 0;

      for (var i = 0; i < items.length; i++) {
        var el = items[i];
        var name = (el.getAttribute('data-name') || '').toLowerCase();
        var dir = el.getAttribute('data-dir') || '';
        var ok = (q === '' || name.indexOf(q) !== -1) && (folder === '' || dir === folder);
        el.classList.toggle('hide', !ok);
        if (ok) visible++;
      }

      if (countEl) countEl.textContent = visible + ' / ' + items.length;
      if (noneEl) noneEl.hidden = visible !== 0;
    }

    if (filterEl) filterEl.addEventListener('input', apply);
    if (folderEl) folderEl.addEventListener('change', apply);
    apply();
  }

  /* ---------- 2) 播放器面板 ---------- */

  function initPlayer() {
    var panel = $('#player');
    if (!panel) return;

    var media = $('#media');
    var titleEl = $('#ptitle');
    var openEl = $('#popen');
    var listEl = $('#list');

    function rows() { return listEl ? $$('.row', listEl) : []; }

    function autoplay() {
      if (!media || typeof media.play !== 'function') return;
      try {
        var p = media.play();
        if (p && typeof p.then === 'function') p.catch(function () { /* 自动播放被拦截 */ });
      } catch (e) { /* 同上,忽略 */ }
    }

    function show(src, title, row) {
      if (!src) return;
      panel.hidden = false;
      panel.setAttribute('data-src', src);
      panel.setAttribute('data-title', title);
      if (media && media.getAttribute('src') !== src) media.setAttribute('src', src);
      if (titleEl) titleEl.textContent = title;
      if (openEl) openEl.setAttribute('href', src);

      var all = rows();
      for (var i = 0; i < all.length; i++) all[i].classList.remove('playing');
      if (row) row.classList.add('playing');

      autoplay();
    }

    function remember(name) {
      try {
        history.replaceState(null, '', location.pathname + '?f=' + encodeURIComponent(name));
      } catch (e) { /* 特殊协议下不允许改写地址 */ }
    }

    if (listEl) {
      listEl.addEventListener('click', function (e) {
        var t = e.target;
        var row = t && t.closest ? t.closest('.row[data-play]') : null;
        if (!row || !listEl.contains(row)) return;
        // 行尾的重命名 / 移动表单不触发播放
        if (t.closest('.ops') || t.closest('form')) return;
        // 按住修饰键时保留浏览器默认行为(新标签页打开)
        if (e.metaKey || e.ctrlKey || e.shiftKey) return;

        e.preventDefault();
        var name = row.getAttribute('data-name') || '';
        show(row.getAttribute('data-url') || '', name, row);
        remember(name);
      });
    }

    // 服务端带 ?f= 渲染时,直接恢复播放
    var initialSrc = panel.getAttribute('data-src') || '';
    if (!initialSrc) return;

    var initialTitle = panel.getAttribute('data-title') || '';
    var match = null;
    var all = rows();
    for (var i = 0; i < all.length; i++) {
      if (all[i].getAttribute('data-url') === initialSrc) { match = all[i]; break; }
    }
    if (!initialTitle && match) initialTitle = match.getAttribute('data-name') || '';
    if (!initialTitle) {
      var tail = initialSrc.split('?')[0].split('/').pop();
      try { initialTitle = decodeURIComponent(tail); } catch (e) { initialTitle = tail; }
    }
    show(initialSrc, initialTitle, match);
  }

  /* ---------- 3) 图片灯箱 ---------- */

  function initLightbox() {
    var box = $('#lightbox');
    var grid = $('#grid');
    if (!box || !grid) return;

    var img = $('#lbimg');
    var titleEl = $('#lbtitle');
    var countEl = $('#lbcount');
    var openEl = $('#lbopen');
    var closeBtn = $('#lbclose');
    var prevBtn = $('#lbprev');
    var nextBtn = $('#lbnext');
    var current = null;

    var all = $$('.thumb', grid);
    for (var i = 0; i < all.length; i++) {
      // 缩略图可聚焦,键盘也能打开
      all[i].setAttribute('tabindex', '0');
      all[i].setAttribute('role', 'button');
    }

    function visibleThumbs() {
      var thumbs = $$('.thumb', grid);
      var out = [];
      for (var i = 0; i < thumbs.length; i++) {
        if (!thumbs[i].classList.contains('hide')) out.push(thumbs[i]);
      }
      return out;
    }

    function labelOf(thumb) {
      var fig = thumb ? thumb.querySelector('figcaption') : null;
      if (fig && fig.textContent) return fig.textContent.trim();
      return thumb ? (thumb.getAttribute('data-name') || '') : '';
    }

    function isOpen() { return !box.hidden; }

    function show(thumb) {
      var seq = visibleThumbs();
      if (!seq.length) return;

      var i = seq.indexOf(thumb);
      if (i < 0) i = 0;
      current = seq[i];

      var url = current.getAttribute('data-url') || '';
      var label = labelOf(current);
      if (img) {
        img.setAttribute('src', url);
        img.setAttribute('alt', label);
      }
      if (titleEl) titleEl.textContent = label;
      if (countEl) countEl.textContent = (i + 1) + ' / ' + seq.length;
      if (openEl) openEl.setAttribute('href', url);

      if (box.hidden) {
        box.hidden = false;
        doc.body.classList.add('lbopen');
      }
    }

    function close() {
      if (box.hidden) return;
      box.hidden = true;
      doc.body.classList.remove('lbopen');
    }

    function step(delta) {
      var seq = visibleThumbs();
      if (!seq.length) return;
      var i = seq.indexOf(current);
      if (i < 0) i = 0;
      show(seq[(i + delta + seq.length) % seq.length]);
    }

    grid.addEventListener('click', function (e) {
      var t = e.target;
      var thumb = t && t.closest ? t.closest('.thumb') : null;
      if (!thumb || !grid.contains(thumb)) return;
      // 缩略图角上的重命名 / 移动表单不打开灯箱
      if (t.closest('.ops') || t.closest('form')) return;
      show(thumb);
    });

    grid.addEventListener('keydown', function (e) {
      if (e.key !== 'Enter' && e.key !== ' ' && e.key !== 'Spacebar') return;
      var t = e.target;
      if (!t || !t.classList || !t.classList.contains('thumb')) return;
      e.preventDefault();
      show(t);
    });

    if (closeBtn) closeBtn.addEventListener('click', close);
    if (prevBtn) prevBtn.addEventListener('click', function () { step(-1); });
    if (nextBtn) nextBtn.addEventListener('click', function () { step(1); });

    box.addEventListener('click', function (e) {
      if (e.target === box) close();
    });

    doc.addEventListener('keydown', function (e) {
      if (!isOpen()) return;
      if (e.key === 'ArrowLeft') {
        e.preventDefault();
        step(-1);
      } else if (e.key === 'ArrowRight') {
        e.preventDefault();
        step(1);
      } else if (e.key === 'Escape') {
        close();
      }
    });
  }

  /* ---------- 4) 阅读器字号 ---------- */

  function initFont() {
    var content = $('#content');
    if (!content) return;

    var inc = $('#fontinc');
    var dec = $('#fontdec');
    var KEY = 'lw-font';
    var MIN = 14;
    var MAX = 30;
    var STEP = 2;
    var size;

    function clamp(v) {
      v = Math.round(v / STEP) * STEP;
      return Math.max(MIN, Math.min(MAX, v));
    }

    var stored = NaN;
    try { stored = parseFloat(window.localStorage.getItem(KEY)); } catch (e) { /* 隐私模式 */ }
    if (!isFinite(stored)) {
      try { stored = parseFloat(window.getComputedStyle(content).fontSize); } catch (e) { stored = NaN; }
    }
    size = clamp(isFinite(stored) && stored > 0 ? stored : 16);
    content.style.fontSize = size + 'px';

    function bump(delta) {
      var next = clamp(size + delta);
      if (next === size) return;
      size = next;
      content.style.fontSize = size + 'px';
      try { window.localStorage.setItem(KEY, String(size)); } catch (e) { /* 忽略 */ }
    }

    if (inc) inc.addEventListener('click', function () { bump(STEP); });
    if (dec) dec.addEventListener('click', function () { bump(-STEP); });
  }

  /* ---------- 5) 目录定位到当前章节 ---------- */

  function initToc() {
    var active = $('#toc .toclink.active');
    if (!active || typeof active.scrollIntoView !== 'function') return;
    try {
      active.scrollIntoView({ block: 'nearest' });
    } catch (e) {
      active.scrollIntoView();
    }
  }

  /* ---------- 6) 文件操作面板(重命名 / 移动) ---------- */

  function initOps() {
    var panels = $$('details.ops');
    if (!panels.length) return;

    function host(el) { return el.closest ? el.closest('.row, .thumb') : null; }

    for (var i = 0; i < panels.length; i++) {
      panels[i].addEventListener('toggle', function () {
        // 图墙用 overflow: visible 才不会把面板裁掉
        var box = host(this);
        if (box) box.classList.toggle('ops-open', this.open);
      });
      panels[i].addEventListener('click', function (e) {
        // 点开时不要顺带触发播放器的行选中
        e.stopPropagation();
      });
    }

    // 一次只开一个面板,免得几行同时展开
    doc.addEventListener('toggle', function (e) {
      var el = e.target;
      if (!el || !el.classList || !el.classList.contains('ops') || !el.open) return;
      for (var i = 0; i < panels.length; i++) {
        if (panels[i] !== el && panels[i].open) panels[i].open = false;
      }
    }, true);
  }

  /* ---------- 7) 上传目标跟随当前文件夹 ---------- */

  function initUpload() {
    var form = $('#upform');
    var upDir = $('#updir');
    var folder = $('#folder');
    if (!upDir) return;

    function sync() {
      var want = folder ? String(folder.value || '') : '';
      var has = false;
      for (var i = 0; i < upDir.options.length; i++) {
        if (upDir.options[i].value === want) { has = true; break; }
      }
      upDir.value = has ? want : '';
    }

    if (folder) folder.addEventListener('change', sync);

    if (form) {
      form.addEventListener('submit', function (e) {
        var file = $('#upfile');
        if (file && file.files && file.files.length === 0) {
          e.preventDefault();
          window.alert('先选要上传的文件');
        }
      });
    }

    sync();
  }

  function boot() {
    var steps = [initFilter, initPlayer, initLightbox, initFont, initToc, initOps, initUpload];
    for (var i = 0; i < steps.length; i++) {
      // 单项出错不影响其它功能
      try { steps[i](); } catch (e) { /* 忽略 */ }
    }
  }

  if (doc.readyState === 'loading') doc.addEventListener('DOMContentLoaded', boot);
  else boot();
})();
