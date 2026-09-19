/* light-web 前端脚本 · 经典脚本,无依赖、无全局污染
   筛选表单(自动提交)/ 播放器(音频行 + 视频图墙浮层)/ 灯箱 / 阅读器字号 / 目录定位 /
   文件操作面板 / 上传。缺元素即静默跳过。 */
(function () {
  'use strict';

  var doc = document;

  function $(sel) { return doc.querySelector(sel); }

  function $$(sel, root) {
    return Array.prototype.slice.call((root || doc).querySelectorAll(sel));
  }

  /* ---------- 1) 筛选表单:改完自动提交 ---------- */

  // 筛选搬到服务端做(列表已分页,只筛当前页没有意义):文件夹一改就提交,
  // 关键词停下打字 350ms 再提交。表单本身是退路,禁用 JavaScript 时照常可用。
  function initFilter() {
    var form = $('#filterform');
    if (!form) return;

    var input = $('#filter');
    var folder = $('#folder');
    var timer = 0;
    var DELAY = 350;

    function apply() {
      if (timer) {
        window.clearTimeout(timer);
        timer = 0;
      }
      form.submit();
    }

    if (folder) folder.addEventListener('change', apply);
    if (input) {
      input.addEventListener('input', function (e) {
        if (e && e.isComposing) return; // 输入法组字中,等落字再提交
        if (timer) window.clearTimeout(timer);
        timer = window.setTimeout(apply, DELAY);
      });
    }
  }

  /* ---------- 2) 播放器面板 ---------- */

  // 浏览器播不了的视频(rmvb / mkv / avi …)由服务端现转 HLS:进页面先问一次
  // /api/transcode 拿权威的扩展名表,问不到就按这份兜底表判断。
  var tcExts = { rmvb: 1, mkv: 1, avi: 1, flv: 1, wmv: 1, ts: 1, mpeg: 1, mpg: 1, '3gp': 1, f4v: 1, kux: 1, qmv: 1 };
  var hls = null;     // 当前挂着的 hls.js 实例(原生支持 HLS 的浏览器用不到)
  var hlsRetry = 0;   // 转码产物边写边播,偶发取流失败先重试几次
  var tcToken = 0;    // 换文件就 +1,旧的轮询看到号码变了就自己退出

  function siteBase() {
    return doc.body ? (doc.body.getAttribute('data-base') || '') : '';
  }

  // /media/<模块>/<相对路径> → {kind, rel};不是媒体直链就返回 null
  function mediaInfo(url) {
    var m = /\/media\/([^\/]+)\/(.+)$/.exec(url || '');
    if (!m) return null;
    var rel = m[2];
    try { rel = decodeURIComponent(rel); } catch (e) { /* 解不开就用原串 */ }
    return { kind: m[1], rel: rel };
  }

  function isTcExt(name) {
    var ext = (name.split('.').pop() || '').toLowerCase();
    return !!tcExts[ext];
  }

  // 播放器右侧的状态文字(转码进度 / 失败原因);页面上没有这个元素时静默跳过
  function status(text, bad) {
    var el = $('#pstat');
    if (!el) return;
    el.textContent = text || '';
    el.classList.toggle('bad', !!bad);
  }

  function destroyHls() {
    if (!hls) return;
    try { hls.destroy(); } catch (e) { /* 忽略 */ }
    hls = null;
  }

  // 用 HLS 播放:优先 hls.js(它把分片喂给 MSE);只有在没有 hls.js 时才把播放列表
  // 直接交给浏览器 —— Chromium 的 canPlayType('application/vnd.apple.mpegurl') 会回 "maybe",
  // 但 <video> 直接吃 m3u8 是解不开的,真能原生播 HLS 的只有 Safari / iOS。
  function playHls(media, url) {
    destroyHls();
    hlsRetry = 0;
    if (!media) return false;
    if (window.Hls && window.Hls.isSupported()) {
      hls = new window.Hls({ enableWorker: true });
      hls.loadSource(url);
      hls.attachMedia(media);
      hls.on(window.Hls.Events.ERROR, function (_, data) {
        if (!data || !data.fatal) return;
        // 转码产物是边写边播的,偶发的网络/解码失败先重试,别直接判死
        if (data.type === window.Hls.ErrorTypes.NETWORK_ERROR && hlsRetry < 3) {
          hlsRetry++;
          status('取流出错,重试中(' + hlsRetry + '/3)…', true);
          hls.startLoad();
        } else if (data.type === window.Hls.ErrorTypes.MEDIA_ERROR && hlsRetry < 3) {
          hlsRetry++;
          status('解码出错,尝试恢复…', true);
          hls.recoverMediaError();
        } else {
          status('播放失败:' + (data.details || data.type), true);
          destroyHls();
        }
      });
      return true;
    }
    if (media.canPlayType && media.canPlayType('application/vnd.apple.mpegurl')) {
      media.setAttribute('src', url);
      media.load();
      return true;
    }
    return false;
  }

  // 问一次服务端哪些扩展名要转码(它按 video 模块的扩展名算);失败就保持兜底表。
  function initTranscode() {
    fetch(siteBase() + '/api/transcode', { headers: { 'Accept': 'application/json' } })
      .then(function (r) { return r.json(); })
      .then(function (d) {
        if (!d || !d.enabled || !d.exts || !d.exts.length) return;
        var set = {};
        for (var i = 0; i < d.exts.length; i++) set[d.exts[i]] = 1;
        tcExts = set;
      })
      .catch(function () { /* 拿不到就按兜底表判断 */ });
  }

  function initPlayer() {
    var panel = $('#player');
    if (!panel) return;

    var media = $('#media');
    var titleEl = $('#ptitle');
    var openEl = $('#popen');
    var listEl = $('#list');
    var gridEl = $('#grid'); // 视频图墙:点哪一格就播哪一个
    var current = null;      // 正在播的那一格

    initTranscode();

    // 可播的格子:音频是列表里的一行,视频是图墙上的一格。
    // 上一个 / 下一个就在这一页的格子之间走(筛选由服务端做,页面上不会藏格子)。
    function cells() {
      var out = listEl ? $$('.row[data-play]', listEl) : [];
      return gridEl ? out.concat($$('.thumb[data-play]', gridEl)) : out;
    }

    function autoplay() {
      if (!media || typeof media.play !== 'function') return;
      try {
        var p = media.play();
        if (p && typeof p.then === 'function') p.catch(function () { /* 自动播放被拦截 */ });
      } catch (e) { /* 同上,忽略 */ }
    }

    function mark(cell) {
      var all = cells();
      for (var i = 0; i < all.length; i++) all[i].classList.remove('playing');
      current = cell || null;
      if (cell) cell.classList.add('playing');
    }

    // 亮出播放面板:视频图墙那份是浮层,顺带锁住背后的页面滚动
    function reveal() {
      panel.hidden = false;
      if (gridEl) doc.body.classList.add('vopen');
    }

    // 直连播放:浏览器原生支持的格式走这条
    function show(src, title, cell) {
      if (!src) return;
      destroyHls();
      reveal();
      panel.setAttribute('data-src', src);
      panel.setAttribute('data-title', title);
      if (media && media.getAttribute('src') !== src) media.setAttribute('src', src);
      if (titleEl) titleEl.textContent = title;
      if (openEl) openEl.setAttribute('href', src);

      mark(cell);
      status('');
      autoplay();
    }

    // 记住在播的是哪个文件:面板与"新窗口打开"都留原文件直链,刷新/分享照旧。
    function prepare(url, title, cell) {
      reveal();
      panel.setAttribute('data-src', url);
      panel.setAttribute('data-title', title);
      if (titleEl) titleEl.textContent = title;
      if (openEl) openEl.setAttribute('href', url);
      // 深链渲染时 <video> 上带着原文件地址;这条路径要交给 hls.js 接管,先把原生源撤掉
      if (media && media.hasAttribute('src')) {
        media.removeAttribute('src');
        if (typeof media.load === 'function') media.load();
      }
      mark(cell);
    }

    // 播放一个文件:能直连的直连;要转码的先轮询接口,转到第一个分片就开播,之后边转边放。
    function play(url, title, cell) {
      var info = mediaInfo(url);
      var token = ++tcToken;
      if (!info || !isTcExt(info.rel)) { show(url, title, cell); return; }

      prepare(url, title, cell);
      status('转码中…');

      var api = siteBase() + '/api/transcode?kind=' + encodeURIComponent(info.kind) +
        '&rel=' + encodeURIComponent(info.rel);
      var deadline = Date.now() + 60 * 60 * 1000;
      var playing = false;

      function begin(hlsUrl) {
        playing = true;
        if (!playHls(media, hlsUrl)) status('这台浏览器不支持 HLS 播放', true);
        else autoplay();
      }

      function poll() {
        if (token !== tcToken) return;
        fetch(api, { headers: { 'Accept': 'application/json' } })
          .then(function (r) { return r.ok ? r.json() : null; })
          .then(function (d) {
            if (token !== tcToken) return;
            // 服务端说这个格式不用转码(比如配置改过),退回直连
            if (!d) { show(url, title, cell); return; }
            if (d.state === 'disabled' || d.state === 'error' || d.state === 'busy') {
              status(d.error || '转码不可用', true);
              return;
            }
            if (d.state === 'ready') {
              if (!playing) begin(d.url);
              status('');
              return;
            }
            if (!playing && d.segments > 0) begin(d.url);
            if (playing) status('转码中… 可以拖动进度');
            else if (d.percent != null) status('转码中… ' + d.percent + '%');
            else status('转码中…');
            if (Date.now() > deadline) { status('转码等太久了,稍后再试', true); return; }
            window.setTimeout(poll, 1200);
          })
          .catch(function (e) {
            if (token === tcToken) status('转码请求失败:' + e.message, true);
          });
      }

      poll();
    }

    // 把正在看的文件写进地址栏(?f=),页码与筛选条件都留着:
    // 刷新 / 分享之后仍旧停在那一页、筛的还是同一批,不会跳回第一页。
    function remember(name) {
      try {
        var q = new URLSearchParams(location.search);
        q.set('f', name);
        history.replaceState(null, '', location.pathname + '?' + q.toString());
      } catch (e) { /* 特殊协议下不允许改写地址 */ }
    }

    function openCell(cell) {
      var name = cell.getAttribute('data-name') || '';
      play(cell.getAttribute('data-url') || '', name, cell);
      remember(name);
    }

    // 列表行与图墙瓦片的点击都走这里:行尾 / 格角的 ⋯ 面板不触发播放,
    // 按住修饰键时保留 <a> 的原行为(新标签页打开)。
    function bindCells(root) {
      if (!root) return;
      root.addEventListener('click', function (e) {
        var t = e.target;
        var cell = t && t.closest ? t.closest('[data-play]') : null;
        if (!cell || !root.contains(cell)) return;
        if (t.closest('.ops') || t.closest('form')) return;
        if (e.metaKey || e.ctrlKey || e.shiftKey) return;
        e.preventDefault();
        openCell(cell);
      });
    }

    bindCells(listEl);
    bindCells(gridEl);

    // 浮层上的按钮与键盘:关掉 / 上一个 / 下一个(音频页没有这些元素,静默跳过)
    var closeBtn = $('#vpclose');
    var prevBtn = $('#vprev');
    var nextBtn = $('#vnext');

    function isOpen() { return !panel.hidden; }

    function close() {
      if (panel.hidden) return;
      panel.hidden = true;
      doc.body.classList.remove('vopen');
      tcToken++; // 正在轮询的转码任务到此为止
      destroyHls();
      if (media && typeof media.pause === 'function') media.pause();
    }

    function step(delta) {
      var seq = cells();
      if (!seq.length) return;
      var i = seq.indexOf(current);
      if (i < 0) i = 0;
      openCell(seq[(i + delta + seq.length) % seq.length]);
    }

    if (closeBtn) closeBtn.addEventListener('click', close);
    if (prevBtn) prevBtn.addEventListener('click', function () { step(-1); });
    if (nextBtn) nextBtn.addEventListener('click', function () { step(1); });

    if (gridEl) {
      // 点浮层的背景(视频之外的暗场)关掉
      panel.addEventListener('click', function (e) {
        if (e.target === panel) close();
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

    // 服务端带 ?f= 渲染时,直接恢复播放
    var initialSrc = panel.getAttribute('data-src') || '';
    if (!initialSrc) return;

    var initialTitle = panel.getAttribute('data-title') || '';
    var match = null;
    var all = cells();
    for (var i = 0; i < all.length; i++) {
      if (all[i].getAttribute('data-url') === initialSrc) { match = all[i]; break; }
    }
    if (!initialTitle && match) initialTitle = match.getAttribute('data-name') || '';
    if (!initialTitle) {
      var tail = initialSrc.split('?')[0].split('/').pop();
      try { initialTitle = decodeURIComponent(tail); } catch (e) { initialTitle = tail; }
    }
    play(initialSrc, initialTitle, match);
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

    // 图墙上的全部瓦片,也是灯箱里"上一张 / 下一张"的序列
    //(筛选是服务端做的,这一页剩下的就是要看的那些)。
    function thumbs() { return $$('.thumb', grid); }

    var all = thumbs();
    for (var i = 0; i < all.length; i++) {
      // 缩略图可聚焦,键盘也能打开
      all[i].setAttribute('tabindex', '0');
      all[i].setAttribute('role', 'button');
    }

    function labelOf(thumb) {
      if (!thumb) return '';
      // 只取文件名那一格:figcaption 里还有整块 ⋯ 操作面板,它的 重命名 / 移动 /
      // 删除 是 textContent 的一部分(面板收起也照样算),整块读过来会在灯箱
      // 底部变成「文件名 ⋯ 重命名 移动 删除」。
      var name = thumb.querySelector('.fname');
      if (name && name.textContent) return name.textContent.trim();
      return thumb.getAttribute('data-name') || '';
    }

    function isOpen() { return !box.hidden; }

    function show(thumb) {
      var seq = thumbs();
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
      var seq = thumbs();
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

  /* ---------- 3b) 视频图墙:抽不出预览帧的瓦片 ---------- */

  // 预览帧由服务端抽(见 poster.go):没装 ffmpeg 或解不开的片子那里是 404,
  // 把那一格换成占位图就行 —— <img> 的 error 不冒泡,只能在捕获阶段听。
  function initPoster() {
    var grid = $('#grid');
    if (!grid) return;
    grid.addEventListener('error', function (e) {
      var img = e.target;
      var cell = img && img.closest ? img.closest('.vthumb') : null;
      if (cell) cell.classList.add('noposter');
    }, true);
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

  /* ---------- 6) 文件操作面板(重命名 / 移动 / 删除) ---------- */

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

  /* ---------- 7) 上传 ---------- */

  // 上传目标由服务端按当前文件夹渲染(列表上的文件夹筛选是整页刷新的,
  // 回到页面时上传目标就是筛出来的那个文件夹),这里只挡一下空提交。
  function initUpload() {
    var form = $('#upform');
    if (!form) return;

    form.addEventListener('submit', function (e) {
      var file = $('#upfile');
      if (file && file.files && file.files.length === 0) {
        e.preventDefault();
        window.alert('先选要上传的文件');
      }
    });
  }

  function boot() {
    var steps = [initFilter, initPlayer, initLightbox, initPoster, initFont, initToc, initOps, initUpload];
    for (var i = 0; i < steps.length; i++) {
      // 单项出错不影响其它功能
      try { steps[i](); } catch (e) { /* 忽略 */ }
    }
  }

  if (doc.readyState === 'loading') doc.addEventListener('DOMContentLoaded', boot);
  else boot();
})();
