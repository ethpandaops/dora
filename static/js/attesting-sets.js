(function () {
  'use strict';

  var ROLE_CORE = 0;
  var ROLE_ORBIT = 1;
  var ROLE_CANDIDATE = 2;
  var ROLE_INELIGIBLE = 3;
  var ROLE_INACTIVE = 4;
  var ROLE_UNKNOWN = 255;
  var ROLE_NAMES = { 0: 'core', 1: 'orbit', 2: 'candidate', 3: 'not eligible', 4: 'not active', 255: 'not drawn' };
  var VOTE_NAMES = { 0: 'unknown', 1: 'included', 2: 'missed', 3: 'pending' };

  var CORE_RGB = [230, 159, 0];
  var ORBIT_RGB = [86, 180, 233];
  var INELIGIBLE_RGB = [204, 121, 167];
  var MISSED_RGB = [213, 94, 0];

  var MAX_EFFECTIVE_BALANCE = 2048;
  var GOLDEN_ANGLE = Math.PI * (3 - Math.sqrt(5));
  var TWO_PI = Math.PI * 2;
  var DRIFT_PERIOD = 180000;
  var TRANSITION_MS = 1500;
  var TRANSITION_STAGGER = 700;

  var reducedMotionQuery = window.matchMedia ? window.matchMedia('(prefers-reduced-motion: reduce)') : null;

  function hash01(value, salt) {
    var lo = value >>> 0;
    var hi = Math.floor(value / 4294967296) >>> 0;
    var h = Math.imul(lo ^ Math.imul(salt + 1, 0x9e3779b1), 0x85ebca6b) ^ hi;
    h = Math.imul(h ^ (h >>> 16), 0x85ebca6b);
    h = Math.imul(h ^ (h >>> 13), 0xc2b2ae35);
    h ^= h >>> 16;
    return (h >>> 0) / 4294967296;
  }

  function decodeBytes(value) {
    if (value === null || value === undefined) {
      return null;
    }
    if (typeof value === 'string') {
      var bin = atob(value);
      var out = new Uint8Array(bin.length);
      for (var i = 0; i < bin.length; i++) {
        out[i] = bin.charCodeAt(i);
      }
      return out;
    }
    return Uint8Array.from(value);
  }

  function rgba(rgb, alpha) {
    return 'rgba(' + rgb[0] + ',' + rgb[1] + ',' + rgb[2] + ',' + alpha + ')';
  }

  function mixRgb(a, b, t) {
    return [
      Math.round(a[0] + (b[0] - a[0]) * t),
      Math.round(a[1] + (b[1] - a[1]) * t),
      Math.round(a[2] + (b[2] - a[2]) * t),
    ];
  }

  function easeInOutCubic(t) {
    return t < 0.5 ? 4 * t * t * t : 1 - Math.pow(-2 * t + 2, 3) / 2;
  }

  function escapeHtml(text) {
    return String(text).replace(/[&<>"']/g, function (c) {
      return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c];
    });
  }

  function normalizeData(raw) {
    var deltas = raw.indexDeltas || [];
    var count = deltas.length;
    var indices = new Float64Array(count);
    var index = 0;
    for (var i = 0; i < count; i++) {
      index += deltas[i];
      indices[i] = index;
    }
    var data = {
      epoch: raw.epoch,
      coreSize: raw.coreSize || 0,
      orbitSize: raw.orbitSize || 0,
      outsideCount: raw.outsideCount || 0,
      outsideDrawn: raw.outsideDrawn || 0,
      count: count,
      indices: indices,
      roles: decodeBytes(raw.roles) || new Uint8Array(count),
      prevRoles: raw.hasPrev ? decodeBytes(raw.prevRoles) : null,
      balances: raw.balances || [],
      attested: decodeBytes(raw.attested) || new Uint8Array(count),
      nameRefs: raw.nameRefs || [],
      names: raw.names || [],
      coreOrder: raw.coreOrder || [],
    };
    if (data.prevRoles && data.prevRoles.length !== data.count) {
      data.prevRoles = null;
    }
    return data;
  }

  function nameOf(data, j) {
    var ref = data.nameRefs[j];
    return ref ? data.names[ref - 1] || '' : '';
  }

  function OrbitView(stage, canvas, tooltip) {
    this.stage = stage;
    this.canvas = canvas;
    this.ctx = canvas.getContext('2d');
    this.tooltip = tooltip;
    this.staticLayer = document.createElement('canvas');
    this.staticCtx = this.staticLayer.getContext('2d');
    this.width = 0;
    this.height = 0;
    this.dpr = 1;
    this.data = null;
    this.paused = false;
    this.reducedMotion = !!(reducedMotionQuery && reducedMotionQuery.matches);
    this.driftOffset = 0;
    this.lastTs = 0;
    this.transition = null;
    this.frameRequested = false;
    this.hoverIndex = -1;
    this.pinned = false;
    this.pointerX = 0;
    this.pointerY = 0;
    this.stats = { initMs: 0, drawMs: [], frameIntervals: [], frames: 0 };
    this.entered = [];
    this.left = [];
    this.mover = new Uint8Array(0);
    this.prevRoles = null;
    this.theme = null;
    this.bindEvents();
  }

  OrbitView.prototype.bindEvents = function () {
    var self = this;
    if (window.ResizeObserver) {
      this.resizeObserver = new ResizeObserver(function () {
        self.resize();
      });
      this.resizeObserver.observe(this.stage);
    } else {
      window.addEventListener('resize', function () {
        self.resize();
      });
    }
    new MutationObserver(function () {
      self.readTheme();
      self.rebuild();
    }).observe(document.documentElement, { attributes: true, attributeFilter: ['data-bs-theme'] });
    if (reducedMotionQuery && reducedMotionQuery.addEventListener) {
      reducedMotionQuery.addEventListener('change', function (e) {
        self.reducedMotion = e.matches;
        self.requestFrame();
      });
    }
    var lastPointerType = 'mouse';
    this.canvas.addEventListener('pointerdown', function (e) {
      lastPointerType = e.pointerType || 'mouse';
    });
    this.canvas.addEventListener('mousemove', function (e) {
      if (self.pinned || lastPointerType !== 'mouse') {
        return;
      }
      var rect = self.canvas.getBoundingClientRect();
      self.pointerX = e.clientX - rect.left;
      self.pointerY = e.clientY - rect.top;
      self.updateHover();
    });
    this.canvas.addEventListener('mouseleave', function () {
      if (!self.pinned) {
        self.setHover(-1);
      }
    });
    this.canvas.addEventListener('click', function (e) {
      if (lastPointerType === 'mouse') {
        if (self.hoverIndex >= 0) {
          window.location.href = '/validator/' + self.data.indices[self.hoverIndex];
        }
        return;
      }
      var rect = self.canvas.getBoundingClientRect();
      self.pointerX = e.clientX - rect.left;
      self.pointerY = e.clientY - rect.top;
      self.pinned = true;
      self.updateHover();
      if (self.hoverIndex < 0) {
        self.unpin();
      }
    });
    this.tooltip.addEventListener('click', function (e) {
      if (e.target.closest && e.target.closest('.as-tt-close')) {
        self.unpin();
      }
    });
    document.addEventListener('click', function (e) {
      if (self.pinned && !self.stage.contains(e.target)) {
        self.unpin();
      }
    });
  };

  OrbitView.prototype.unpin = function () {
    this.pinned = false;
    this.tooltip.classList.remove('as-tooltip-pinned');
    this.setHover(-1);
  };

  OrbitView.prototype.readTheme = function () {
    var style = getComputedStyle(document.documentElement);
    var dark = document.documentElement.getAttribute('data-bs-theme') === 'dark';
    this.theme = {
      dark: dark,
      text: style.getPropertyValue('--bs-emphasis-color').trim() || (dark ? '#fff' : '#000'),
      muted: style.getPropertyValue('--bs-secondary-color').trim() || '#888',
      bg: dark ? 'rgba(11,16,32,0.78)' : 'rgba(255,255,255,0.82)',
      star: dark ? [176, 190, 222] : [74, 88, 120],
      ring: dark ? 'rgba(86,180,233,0.22)' : 'rgba(40,120,180,0.22)',
      coreHi: dark ? [255, 236, 179] : [255, 205, 90],
      coreLo: dark ? [176, 112, 0] : [160, 95, 0],
      font: style.getPropertyValue('--bs-body-font-family').trim() || 'sans-serif',
    };
  };

  OrbitView.prototype.setData = function (data, prevRoles) {
    var start = performance.now();
    this.data = data;
    this.transition = null;
    this.entered = [];
    this.left = [];
    this.mover = new Uint8Array(data.count);
    this.prevRoles = null;
    this.hoverIndex = -1;
    this.pinned = false;
    this.tooltip.classList.remove('as-tooltip-pinned');
    this.tooltip.hidden = true;
    if (!this.theme) {
      this.readTheme();
    }
    this.resize(true);
    this.startTransition(prevRoles !== undefined ? prevRoles : data.prevRoles);
    this.draw(performance.now());
    this.stats.initMs = performance.now() - start;
    this.requestFrame();
  };

  OrbitView.prototype.resize = function (force) {
    var rect = this.stage.getBoundingClientRect();
    var width = Math.max(1, Math.round(rect.width));
    var height = Math.max(1, Math.round(rect.height));
    var dpr = Math.min(window.devicePixelRatio || 1, 2);
    if (!force && width === this.width && height === this.height && dpr === this.dpr) {
      return;
    }
    this.width = width;
    this.height = height;
    this.dpr = dpr;
    this.canvas.width = Math.round(width * dpr);
    this.canvas.height = Math.round(height * dpr);
    this.staticLayer.width = this.canvas.width;
    this.staticLayer.height = this.canvas.height;
    if (this.data) {
      this.layout();
      this.buildStaticLayer();
      this.draw(performance.now());
    }
  };

  OrbitView.prototype.rebuild = function () {
    if (!this.data) {
      return;
    }
    this.buildStaticLayer();
    this.draw(performance.now());
  };

  OrbitView.prototype.layout = function () {
    var d = this.data;
    var n = d.count;
    var w = this.width;
    var h = this.height;
    var cx = w / 2;
    var cy = h / 2;
    var radius = Math.min(w, h) / 2 - 14;
    var coreRadius = radius * 0.4;
    var orbitRadius = radius * 0.68;
    var starInner = radius * 0.8;


    var coreRank = new Int32Array(n).fill(-1);
    for (var r = 0; r < d.coreOrder.length; r++) {
      if (d.coreOrder[r] < n) {
        coreRank[d.coreOrder[r]] = r;
      }
    }
    var coreCount = Math.max(1, d.coreOrder.length);
    var orbitCount = 0;
    for (var i = 0; i < n; i++) {
      if (d.roles[i] === ROLE_ORBIT) {
        orbitCount++;
      }
    }
    this.orbitCount = orbitCount;
    orbitCount = Math.max(1, orbitCount);

    var coreSpacing = Math.sqrt((Math.PI * coreRadius * coreRadius) / coreCount);
    var coreDot = Math.max(0.9, Math.min(9, coreSpacing * 0.36));
    var orbitDot = Math.max(2.2, Math.min(8, ((TWO_PI * orbitRadius) / orbitCount) * 0.3));

    this.geo = { cx: cx, cy: cy, radius: radius, coreRadius: coreRadius, orbitRadius: orbitRadius, starInner: starInner, coreDot: coreDot * 1.28, orbitDot: orbitDot * 1.3 };

    this.posX = new Float32Array(n);
    this.posY = new Float32Array(n);
    this.angle = new Float32Array(n);
    this.ringR = new Float32Array(n);
    this.size = new Float32Array(n);
    this.shade = new Float32Array(n);
    this.rank = new Int32Array(n);

    var orbitPos = 0;
    for (var j = 0; j < n; j++) {
      var index = d.indices[j];
      var role = d.roles[j];
      var bf = Math.sqrt(Math.min(1, (d.balances[j] || 0) / MAX_EFFECTIVE_BALANCE));
      this.rank[j] = -1;
      if (role === ROLE_CORE) {
        var rank = coreRank[j] >= 0 ? coreRank[j] : j % coreCount;
        var rr = coreRadius * Math.sqrt((rank + 0.5) / coreCount);
        var ra = rank * GOLDEN_ANGLE;
        this.posX[j] = cx + rr * Math.cos(ra);
        this.posY[j] = cy + rr * Math.sin(ra);
        this.size[j] = coreDot * (0.78 + 0.5 * bf);
        this.shade[j] = Math.min(1, 0.35 + 0.4 * bf + 0.45 * (1 - rank / coreCount));
        this.rank[j] = rank;
      } else if (role === ROLE_ORBIT) {
        this.angle[j] = (orbitPos / orbitCount) * TWO_PI - Math.PI / 2;
        this.ringR[j] = orbitRadius + (hash01(index, 3) - 0.5) * radius * 0.06;
        this.size[j] = orbitDot * (0.85 + 0.45 * bf);
        this.shade[j] = 0.75 + 0.25 * bf;
        orbitPos++;
      } else {
        var star = this.starPosition(index);
        this.posX[j] = star[0];
        this.posY[j] = star[1];
        this.size[j] = role === ROLE_INELIGIBLE ? 2.6 : 0.75 + 0.9 * bf + hash01(index, 9) * 0.35;
        this.shade[j] = 0.3 + hash01(index, 4) * 0.45;
      }
    }
  };

  OrbitView.prototype.starPosition = function (index) {
    var g = this.geo;
    var margin = 6;
    for (var attempt = 0; attempt < 8; attempt++) {
      var sx = margin + hash01(index, 20 + attempt * 2) * (this.width - margin * 2);
      var sy = margin + hash01(index, 21 + attempt * 2) * (this.height - margin * 2);
      var ddx = sx - g.cx;
      var ddy = sy - g.cy;
      if (ddx * ddx + ddy * ddy > g.starInner * g.starInner) {
        return [sx, sy];
      }
    }
    var angle = hash01(index, 1) * TWO_PI;
    var cos = Math.cos(angle);
    var sin = Math.sin(angle);
    var limitX = Math.abs(cos) > 1e-6 ? (this.width / 2 - 4) / Math.abs(cos) : Infinity;
    var limitY = Math.abs(sin) > 1e-6 ? (this.height / 2 - 4) / Math.abs(sin) : Infinity;
    var outer = Math.min(limitX, limitY);
    var inner = Math.min(g.starInner, outer * 0.9);
    var r = inner + Math.pow(hash01(index, 2), 0.8) * (outer - inner);
    return [g.cx + r * cos, g.cy + r * sin];
  };

  OrbitView.prototype.previousPosition = function (j, prevRole) {
    var g = this.geo;
    var index = this.data.indices[j];
    if (prevRole === ROLE_CORE) {
      var r = g.coreRadius * Math.sqrt(hash01(index, 5));
      var a = hash01(index, 6) * TWO_PI;
      return [g.cx + r * Math.cos(a), g.cy + r * Math.sin(a)];
    }
    if (prevRole === ROLE_ORBIT) {
      var oa = hash01(index, 7) * TWO_PI + this.driftOffset;
      return [g.cx + g.orbitRadius * Math.cos(oa), g.cy + g.orbitRadius * Math.sin(oa)];
    }
    if (prevRole === ROLE_CANDIDATE || prevRole === ROLE_INELIGIBLE) {
      return this.starPosition(index);
    }
    var ea = hash01(index, 8) * TWO_PI;
    var far = Math.hypot(this.width, this.height) / 2 + 30;
    return [g.cx + far * Math.cos(ea), g.cy + far * Math.sin(ea)];
  };

  OrbitView.prototype.startTransition = function (prevRoles) {
    var d = this.data;
    this.prevRoles = prevRoles || null;
    this.mover = new Uint8Array(d.count);
    this.entered = [];
    this.left = [];
    this.transition = null;
    if (!prevRoles) {
      return;
    }
    var fromX = new Float32Array(d.count);
    var fromY = new Float32Array(d.count);
    var delay = new Float32Array(d.count);
    var bend = new Float32Array(d.count);
    var movers = 0;
    for (var j = 0; j < d.count; j++) {
      var prev = prevRoles[j];
      var role = d.roles[j];
      if (prev === role) {
        continue;
      }
      if (role === ROLE_CORE || role === ROLE_ORBIT) {
        this.entered.push(j);
      }
      if (prev === ROLE_CORE || prev === ROLE_ORBIT) {
        this.left.push(j);
      }
      var from = this.previousPosition(j, prev);
      fromX[j] = from[0];
      fromY[j] = from[1];
      delay[j] = hash01(d.indices[j], 11) * TRANSITION_STAGGER;
      bend[j] = (hash01(d.indices[j], 12) - 0.5) * 0.9;
      this.mover[j] = 1;
      movers++;
    }
    if (movers > 0 && !this.reducedMotion) {
      this.transition = { start: performance.now(), fromX: fromX, fromY: fromY, delay: delay, bend: bend, movers: movers };
    }
    this.buildStaticLayer();
  };

  OrbitView.prototype.replay = function () {
    if (!this.data || !this.data.prevRoles) {
      return;
    }
    this.startTransition(this.data.prevRoles);
    this.requestFrame();
  };

  OrbitView.prototype.currentPosition = function (j, now) {
    var role = this.data.roles[j];
    var x;
    var y;
    if (role === ROLE_ORBIT) {
      var a = this.angle[j] + this.driftOffset;
      x = this.geo.cx + this.ringR[j] * Math.cos(a);
      y = this.geo.cy + this.ringR[j] * Math.sin(a);
    } else {
      x = this.posX[j];
      y = this.posY[j];
    }
    var tr = this.transition;
    if (tr && this.mover[j]) {
      var t = Math.max(0, Math.min(1, (now - tr.start - tr.delay[j]) / TRANSITION_MS));
      if (t < 1) {
        var e = easeInOutCubic(t);
        var sx = tr.fromX[j];
        var sy = tr.fromY[j];
        var mx = (sx + x) / 2 - (y - sy) * tr.bend[j];
        var my = (sy + y) / 2 + (x - sx) * tr.bend[j];
        var u = 1 - e;
        x = u * u * sx + 2 * u * e * mx + e * e * x;
        y = u * u * sy + 2 * u * e * my + e * e * y;
      }
      return [x, y, t];
    }
    return [x, y, 1];
  };

  OrbitView.prototype.buildStaticLayer = function () {
    if (!this.data || !this.posX || this.mover.length !== this.data.count || this.geo.radius < 20) {
      return;
    }
    var ctx = this.staticCtx;
    var d = this.data;
    var th = this.theme;
    var moving = this.transition ? this.mover : null;
    ctx.setTransform(this.dpr, 0, 0, this.dpr, 0, 0);
    ctx.clearRect(0, 0, this.width, this.height);

    var buckets = [[], [], [], []];
    var ineligible = [];
    var left = [];
    var core = [];
    for (var j = 0; j < d.count; j++) {
      if (moving && moving[j]) {
        continue;
      }
      var role = d.roles[j];
      if (role === ROLE_CORE) {
        core.push(j);
      } else if (role === ROLE_INELIGIBLE) {
        ineligible.push(j);
      } else if (role !== ROLE_ORBIT) {
        buckets[Math.min(3, Math.floor(this.shade[j] * 4))].push(j);
      }
      if (this.prevRoles && (this.prevRoles[j] === ROLE_CORE || this.prevRoles[j] === ROLE_ORBIT) && role !== ROLE_CORE && role !== ROLE_ORBIT) {
        left.push(j);
      }
    }

    for (var b = 0; b < buckets.length; b++) {
      if (!buckets[b].length) {
        continue;
      }
      ctx.fillStyle = rgba(th.star, (0.25 + b * 0.18).toFixed(2));
      ctx.beginPath();
      for (var k = 0; k < buckets[b].length; k++) {
        var s = buckets[b][k];
        ctx.moveTo(this.posX[s] + this.size[s], this.posY[s]);
        ctx.arc(this.posX[s], this.posY[s], this.size[s], 0, TWO_PI);
      }
      ctx.fill();
    }

    if (ineligible.length) {
      ctx.strokeStyle = rgba(INELIGIBLE_RGB, 0.9);
      ctx.lineWidth = 1.3;
      ctx.beginPath();
      for (var q = 0; q < ineligible.length; q++) {
        var ie = ineligible[q];
        var sz = this.size[ie];
        ctx.moveTo(this.posX[ie] - sz, this.posY[ie] - sz);
        ctx.lineTo(this.posX[ie] + sz, this.posY[ie] + sz);
        ctx.moveTo(this.posX[ie] + sz, this.posY[ie] - sz);
        ctx.lineTo(this.posX[ie] - sz, this.posY[ie] + sz);
      }
      ctx.stroke();
    }

    if (left.length) {
      ctx.lineWidth = 1.1;
      for (var l = 0; l < left.length; l++) {
        var lj = left[l];
        ctx.strokeStyle = rgba(this.prevRoles[lj] === ROLE_CORE ? CORE_RGB : ORBIT_RGB, 0.85);
        ctx.beginPath();
        ctx.arc(this.posX[lj], this.posY[lj], this.size[lj] + 2.6, 0, TWO_PI);
        ctx.stroke();
      }
    }

    this.drawCore(ctx, core);
  };

  OrbitView.prototype.drawCore = function (ctx, members) {
    if (!members.length) {
      return;
    }
    var th = this.theme;
    var bucketCount = 6;
    var buckets = [];
    for (var b = 0; b < bucketCount; b++) {
      buckets.push([]);
    }
    for (var i = 0; i < members.length; i++) {
      var j = members[i];
      buckets[Math.min(bucketCount - 1, Math.floor(this.shade[j] * bucketCount))].push(j);
    }
    ctx.save();
    if (th.dark) {
      ctx.globalCompositeOperation = 'lighter';
    }
    for (var c = 0; c < bucketCount; c++) {
      var list = buckets[c];
      if (!list.length) {
        continue;
      }
      var level = (c + 0.5) / bucketCount;
      var rgb = mixRgb(th.coreLo, CORE_RGB, Math.min(1, level * 1.6));
      if (level > 0.6) {
        rgb = mixRgb(CORE_RGB, th.coreHi, (level - 0.6) / 0.4);
      }
      var avgSize = this.size[list[0]];
      ctx.shadowColor = rgba(CORE_RGB, th.dark ? 0.85 : 0.45);
      ctx.shadowBlur = Math.min(18, avgSize * (th.dark ? 2.6 : 1.4));
      ctx.fillStyle = rgba(rgb, th.dark ? 0.92 : 0.95);
      ctx.beginPath();
      for (var k = 0; k < list.length; k++) {
        var s = list[k];
        ctx.moveTo(this.posX[s] + this.size[s], this.posY[s]);
        ctx.arc(this.posX[s], this.posY[s], this.size[s], 0, TWO_PI);
      }
      ctx.fill();
    }
    ctx.restore();

    if (!th.dark) {
      ctx.strokeStyle = 'rgba(120,70,0,0.35)';
      ctx.lineWidth = 0.6;
      ctx.beginPath();
      for (var m = 0; m < members.length; m++) {
        var e = members[m];
        if (this.size[e] < 2) {
          continue;
        }
        ctx.moveTo(this.posX[e] + this.size[e], this.posY[e]);
        ctx.arc(this.posX[e], this.posY[e], this.size[e], 0, TWO_PI);
      }
      ctx.stroke();
    }

    var missed = [];
    for (var q = 0; q < members.length; q++) {
      if (this.data.attested[members[q]] === 2) {
        missed.push(members[q]);
      }
    }
    this.strokeRings(ctx, missed, MISSED_RGB, 1, 1.5, 2.2);
  };

  OrbitView.prototype.strokeRings = function (ctx, list, rgb, alpha, width, gap) {
    if (!list.length) {
      return;
    }
    ctx.strokeStyle = rgba(rgb, alpha);
    ctx.lineWidth = width;
    ctx.beginPath();
    for (var i = 0; i < list.length; i++) {
      var j = list[i];
      var r = this.size[j] + gap;
      ctx.moveTo(this.posX[j] + r, this.posY[j]);
      ctx.arc(this.posX[j], this.posY[j], r, 0, TWO_PI);
    }
    ctx.stroke();
  };

  OrbitView.prototype.requestFrame = function () {
    if (this.frameRequested) {
      return;
    }
    var animate = this.transition || (!this.reducedMotion && !this.paused);
    if (!animate) {
      return;
    }
    var self = this;
    this.frameRequested = true;
    requestAnimationFrame(function (ts) {
      self.frameRequested = false;
      self.tick(ts);
    });
  };

  OrbitView.prototype.tick = function (ts) {
    if (this.lastTs) {
      var dt = Math.min(100, ts - this.lastTs);
      this.recordStat(this.stats.frameIntervals, dt);
      if (!this.reducedMotion && !this.paused) {
        this.driftOffset = (this.driftOffset + (dt / DRIFT_PERIOD) * TWO_PI) % TWO_PI;
      }
    }
    this.lastTs = ts;
    var start = performance.now();
    this.draw(start);
    this.recordStat(this.stats.drawMs, performance.now() - start);
    this.stats.frames++;
    if (this.hoverIndex >= 0 && !this.pinned) {
      this.updateHover();
    }
    if (!this.transition && (this.reducedMotion || this.paused)) {
      this.lastTs = 0;
      return;
    }
    this.requestFrame();
  };

  OrbitView.prototype.recordStat = function (list, value) {
    list.push(value);
    if (list.length > 600) {
      list.shift();
    }
  };

  OrbitView.prototype.draw = function (now) {
    if (!this.data || !this.posX || !this.geo || this.geo.radius < 20) {
      return;
    }
    var ctx = this.ctx;
    var d = this.data;
    var g = this.geo;
    var th = this.theme;
    var motion = !this.reducedMotion;
    ctx.setTransform(this.dpr, 0, 0, this.dpr, 0, 0);
    ctx.clearRect(0, 0, this.width, this.height);

    var breath = motion ? 0.82 + 0.18 * Math.sin(now / 2400) : 0.9;
    var halo = ctx.createRadialGradient(g.cx, g.cy, 0, g.cx, g.cy, g.coreRadius * 1.45);
    halo.addColorStop(0, rgba(CORE_RGB, (th.dark ? 0.34 : 0.22) * breath));
    halo.addColorStop(0.55, rgba(CORE_RGB, (th.dark ? 0.12 : 0.08) * breath));
    halo.addColorStop(1, rgba(CORE_RGB, 0));
    ctx.fillStyle = halo;
    ctx.beginPath();
    ctx.arc(g.cx, g.cy, g.coreRadius * 1.45, 0, TWO_PI);
    ctx.fill();

    ctx.strokeStyle = th.ring;
    ctx.lineWidth = 1;
    ctx.setLineDash([2, 6]);
    ctx.beginPath();
    ctx.arc(g.cx, g.cy, g.orbitRadius, 0, TWO_PI);
    ctx.stroke();
    ctx.setLineDash([]);

    ctx.drawImage(this.staticLayer, 0, 0, this.width, this.height);

    var tr = this.transition;
    var done = true;
    var orbitMissed = [];
    var orbitPath = new Path2D();
    for (var j = 0; j < d.count; j++) {
      if (d.roles[j] !== ROLE_ORBIT || (tr && this.mover[j])) {
        continue;
      }
      var a = this.angle[j] + this.driftOffset;
      var x = g.cx + this.ringR[j] * Math.cos(a);
      var y = g.cy + this.ringR[j] * Math.sin(a);
      var s = this.size[j];
      orbitPath.moveTo(x, y - s);
      orbitPath.lineTo(x + s, y);
      orbitPath.lineTo(x, y + s);
      orbitPath.lineTo(x - s, y);
      orbitPath.closePath();
      if (d.attested[j] === 2) {
        orbitMissed.push(x, y, s);
      }
    }
    ctx.save();
    if (th.dark) {
      ctx.shadowColor = rgba(ORBIT_RGB, 0.9);
      ctx.shadowBlur = 10;
    }
    ctx.fillStyle = rgba(ORBIT_RGB, 0.95);
    ctx.fill(orbitPath);
    ctx.restore();
    if (!th.dark) {
      ctx.strokeStyle = 'rgba(20,80,130,0.55)';
      ctx.lineWidth = 0.7;
      ctx.stroke(orbitPath);
    }
    if (orbitMissed.length) {
      ctx.strokeStyle = rgba(MISSED_RGB, 1);
      ctx.lineWidth = 1.5;
      ctx.beginPath();
      for (var m = 0; m < orbitMissed.length; m += 3) {
        var mr = orbitMissed[m + 2] + 3;
        ctx.moveTo(orbitMissed[m] + mr, orbitMissed[m + 1]);
        ctx.arc(orbitMissed[m], orbitMissed[m + 1], mr, 0, TWO_PI);
      }
      ctx.stroke();
    }

    if (tr) {
      done = this.drawMovers(ctx, now);
    }

    if (this.entered.length) {
      var pulse = motion ? 0.45 + 0.4 * (0.5 + 0.5 * Math.sin(now / 420)) : 0.8;
      ctx.strokeStyle = th.text;
      ctx.globalAlpha = pulse;
      ctx.lineWidth = 1.2;
      ctx.setLineDash([2, 2.5]);
      ctx.beginPath();
      for (var e = 0; e < this.entered.length; e++) {
        var ej = this.entered[e];
        var pos = this.currentPosition(ej, now);
        if (pos[2] < 1) {
          continue;
        }
        var er = this.size[ej] + 4.5;
        ctx.moveTo(pos[0] + er, pos[1]);
        ctx.arc(pos[0], pos[1], er, 0, TWO_PI);
      }
      ctx.stroke();
      ctx.setLineDash([]);
      ctx.globalAlpha = 1;
    }

    this.drawLabels(ctx);

    if (this.hoverIndex >= 0) {
      var hp = this.currentPosition(this.hoverIndex, now);
      ctx.strokeStyle = th.text;
      ctx.lineWidth = 1.5;
      ctx.beginPath();
      ctx.arc(hp[0], hp[1], this.size[this.hoverIndex] + 5, 0, TWO_PI);
      ctx.stroke();
    }

    if (tr && done) {
      this.transition = null;
      this.buildStaticLayer();
    }
  };

  OrbitView.prototype.drawMovers = function (ctx, now) {
    var d = this.data;
    var tr = this.transition;
    var done = true;
    var groups = {};
    var trails = new Path2D();
    for (var j = 0; j < d.count; j++) {
      if (!this.mover[j]) {
        continue;
      }
      var pos = this.currentPosition(j, now);
      if (pos[2] < 1) {
        done = false;
        if (pos[2] > 0) {
          var back = this.currentPosition(j, now - 70);
          trails.moveTo(back[0], back[1]);
          trails.lineTo(pos[0], pos[1]);
        }
      }
      var role = d.roles[j];
      var key = role === ROLE_CORE ? 'core' : role === ROLE_ORBIT ? 'orbit' : role === ROLE_INELIGIBLE ? 'ineligible' : 'star';
      if (!groups[key]) {
        groups[key] = new Path2D();
      }
      var path = groups[key];
      var s = this.size[j];
      if (role === ROLE_ORBIT) {
        path.moveTo(pos[0], pos[1] - s);
        path.lineTo(pos[0] + s, pos[1]);
        path.lineTo(pos[0], pos[1] + s);
        path.lineTo(pos[0] - s, pos[1]);
        path.closePath();
      } else if (role === ROLE_INELIGIBLE) {
        path.moveTo(pos[0] - s, pos[1] - s);
        path.lineTo(pos[0] + s, pos[1] + s);
        path.moveTo(pos[0] + s, pos[1] - s);
        path.lineTo(pos[0] - s, pos[1] + s);
      } else {
        path.moveTo(pos[0] + s, pos[1]);
        path.arc(pos[0], pos[1], s, 0, TWO_PI);
      }
    }
    ctx.strokeStyle = this.theme.dark ? 'rgba(255,255,255,0.35)' : 'rgba(0,0,0,0.25)';
    ctx.lineWidth = 1;
    ctx.stroke(trails);
    if (groups.star) {
      ctx.fillStyle = rgba(this.theme.star, 0.85);
      ctx.fill(groups.star);
    }
    if (groups.ineligible) {
      ctx.strokeStyle = rgba(INELIGIBLE_RGB, 0.9);
      ctx.lineWidth = 1.3;
      ctx.stroke(groups.ineligible);
    }
    if (groups.core) {
      ctx.fillStyle = rgba(CORE_RGB, 0.95);
      ctx.fill(groups.core);
    }
    if (groups.orbit) {
      ctx.fillStyle = rgba(ORBIT_RGB, 0.95);
      ctx.fill(groups.orbit);
    }
    return done && now - tr.start > TRANSITION_MS;
  };

  OrbitView.prototype.drawLabels = function (ctx) {
    var g = this.geo;
    var th = this.theme;
    var d = this.data;
    var coreCount = d.coreOrder.length;
    var orbitCount = this.orbitCount;
    ctx.font = '600 12px ' + th.font;
    ctx.textAlign = 'center';
    ctx.textBaseline = 'middle';
    this.pill(ctx, 'CORE  ' + coreCount.toLocaleString('en-US') + ' / ' + d.coreSize.toLocaleString('en-US'), g.cx, g.cy + g.coreRadius + g.coreDot + 14, CORE_RGB);
    this.pill(ctx, 'ORBIT  ' + orbitCount.toLocaleString('en-US') + ' / ' + d.orbitSize.toLocaleString('en-US'), g.cx, g.cy - g.orbitRadius - g.radius * 0.03 - g.orbitDot - 13, ORBIT_RGB);
  };

  OrbitView.prototype.pill = function (ctx, text, x, y, rgb) {
    var th = this.theme;
    var width = ctx.measureText(text).width + 16;
    var height = 20;
    ctx.fillStyle = th.bg;
    ctx.strokeStyle = rgba(rgb, 0.8);
    ctx.lineWidth = 1;
    ctx.beginPath();
    if (ctx.roundRect) {
      ctx.roundRect(x - width / 2, y - height / 2, width, height, 10);
    } else {
      ctx.rect(x - width / 2, y - height / 2, width, height);
    }
    ctx.fill();
    ctx.stroke();
    ctx.fillStyle = th.text;
    ctx.fillText(text, x, y + 0.5);
  };

  OrbitView.prototype.updateHover = function () {
    if (!this.data || !this.posX) {
      return;
    }
    var now = performance.now();
    var best = -1;
    var bestDist = Infinity;
    for (var j = 0; j < this.data.count; j++) {
      var role = this.data.roles[j];
      var x;
      var y;
      if (role === ROLE_ORBIT || (this.transition && this.mover[j])) {
        var pos = this.currentPosition(j, now);
        x = pos[0];
        y = pos[1];
      } else {
        x = this.posX[j];
        y = this.posY[j];
      }
      var dx = x - this.pointerX;
      var dy = y - this.pointerY;
      var dist = dx * dx + dy * dy;
      var reach = Math.max(this.pinned ? 18 : 7, this.size[j] + 3);
      if (dist < reach * reach && dist < bestDist) {
        best = j;
        bestDist = dist;
      }
    }
    this.setHover(best);
  };

  OrbitView.prototype.setHover = function (j) {
    var changed = j !== this.hoverIndex;
    this.hoverIndex = j;
    this.canvas.classList.toggle('as-pointer', j >= 0);
    if (j < 0) {
      this.tooltip.hidden = true;
      if (changed) {
        this.draw(performance.now());
      }
      return;
    }
    var d = this.data;
    var role = d.roles[j];
    var rows = [];
    rows.push(['Role', ROLE_NAMES[role] + (this.rank[j] >= 0 ? ' #' + (this.rank[j] + 1) : '')]);
    rows.push(['Effective balance', (d.balances[j] || 0).toLocaleString('en-US') + ' ETH']);
    if (role === ROLE_CORE || role === ROLE_ORBIT) {
      rows.push(['Vote', VOTE_NAMES[d.attested[j]] || 'unknown']);
    }
    if (this.prevRoles && this.prevRoles[j] !== role) {
      rows.push(['Before', ROLE_NAMES[this.prevRoles[j]] || 'unknown']);
    }
    var name = nameOf(d, j);
    var html = '<div class="as-tt-title">' + escapeHtml(name ? name + ' (' + d.indices[j] + ')' : 'Validator ' + d.indices[j]) + '</div>';
    for (var r = 0; r < rows.length; r++) {
      html += '<div class="as-tt-row"><span>' + escapeHtml(rows[r][0]) + '</span><span>' + escapeHtml(rows[r][1]) + '</span></div>';
    }
    if (this.pinned) {
      html += '<div class="as-tt-actions"><a href="/validator/' + d.indices[j] + '">Open validator <i class="fas fa-chevron-right ms-1"></i></a><button type="button" class="as-tt-close" aria-label="Close"><i class="fas fa-xmark"></i></button></div>';
    }
    this.tooltip.classList.toggle('as-tooltip-pinned', this.pinned);
    this.tooltip.innerHTML = html;
    this.tooltip.hidden = false;
    var tw = this.tooltip.offsetWidth;
    var thh = this.tooltip.offsetHeight;
    var left = this.pointerX + 14;
    var top = this.pointerY + 14;
    if (left + tw > this.width - 6) {
      left = this.pointerX - tw - 14;
    }
    if (top + thh > this.height - 6) {
      top = this.pointerY - thh - 14;
    }
    this.tooltip.style.left = Math.max(6, left) + 'px';
    this.tooltip.style.top = Math.max(6, top) + 'px';
    if (changed) {
      this.draw(performance.now());
    }
  };

  OrbitView.prototype.togglePause = function () {
    this.paused = !this.paused;
    this.lastTs = 0;
    this.requestFrame();
    return this.paused;
  };

  OrbitView.prototype.destroy = function () {
    this.data = null;
    this.transition = null;
    if (this.resizeObserver) {
      this.resizeObserver.disconnect();
    }
  };

  function fetchData(src) {
    return fetch(src, { credentials: 'same-origin' }).then(function (res) {
      if (!res.ok) {
        return res.text().then(function (text) {
          throw new Error(text.trim() || 'HTTP ' + res.status);
        });
      }
      return res.json();
    }).then(normalizeData);
  }

  function epochOfUrl(url) {
    var epoch = new URL(url, window.location.href).searchParams.get('epoch');
    return epoch === null ? NaN : parseInt(epoch, 10);
  }

  function AttestingSetsPage() {
    this.content = document.getElementById('attesting-sets-content');
    this.view = null;
    this.loading = false;
    this.dataRequest = 0;
    this.init();
  }

  AttestingSetsPage.prototype.init = function () {
    var self = this;
    this.setupView();
    this.setupScrubber();
    document.addEventListener('click', function (e) {
      if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0 || !e.target.closest) {
        return;
      }
      var epochLink = e.target.closest('.as-epoch-link');
      if (epochLink) {
        e.preventDefault();
        self.loadEpoch(epochLink.href, true);
        return;
      }
      if (e.target.closest('#as-retry')) {
        self.loadData();
        return;
      }
      var membersLink = e.target.closest('#as-members a.as-members-link, #as-members .pagination a.page-link');
      if (membersLink && membersLink.getAttribute('href') && membersLink.getAttribute('href') !== '#') {
        e.preventDefault();
        self.loadMembers(membersLink.href, true);
      }
    });
    document.addEventListener('submit', function (e) {
      var form = e.target;
      if (!form.closest || !form.closest('#as-members')) {
        return;
      }
      e.preventDefault();
      var params = new URLSearchParams();
      new FormData(form).forEach(function (value, key) {
        if (value !== '') {
          params.append(key, value);
        }
      });
      self.loadMembers(new URL(form.getAttribute('action') || window.location.pathname, window.location.href).pathname + '?' + params.toString(), true);
    });
    window.addEventListener('popstate', function (e) {
      if (!e.state || !e.state.url) {
        return;
      }
      var current = self.content ? parseInt(self.content.getAttribute('data-epoch'), 10) : NaN;
      if (epochOfUrl(e.state.url) === current) {
        self.loadMembers(e.state.url, false);
      } else {
        self.loadEpoch(e.state.url, false);
      }
    });
    history.replaceState({ url: window.location.href }, '', window.location.href);
  };

  AttestingSetsPage.prototype.setupView = function () {
    var stage = document.getElementById('as-stage');
    if (!stage || this.view) {
      if (stage) {
        this.loadData();
      }
      return;
    }
    var view = new OrbitView(stage, document.getElementById('as-canvas'), document.getElementById('as-tooltip'));
    this.view = view;
    window.attestingSetsView = view;
    var replay = document.getElementById('as-replay');
    var pause = document.getElementById('as-pause');
    replay.addEventListener('click', function () {
      view.replay();
    });
    if (view.reducedMotion) {
      pause.disabled = true;
      pause.title = 'Motion is off because reduced motion is requested';
    }
    pause.addEventListener('click', function () {
      var paused = view.togglePause();
      pause.innerHTML = paused ? '<i class="fas fa-play"></i>' : '<i class="fas fa-pause"></i>';
    });
    this.loadData();
  };

  AttestingSetsPage.prototype.showStatus = function (state, message) {
    var status = document.getElementById('as-status');
    if (!status) {
      return;
    }
    status.hidden = state === 'ready';
    status.querySelector('.as-status-loading').hidden = state !== 'loading';
    status.querySelector('.as-status-error').hidden = state !== 'error';
    if (state === 'error') {
      status.querySelector('.as-status-message').textContent = message || 'The attesting set could not be loaded.';
    }
  };

  AttestingSetsPage.prototype.loadData = function (pending, oldData) {
    var self = this;
    var stage = document.getElementById('as-stage');
    if (!stage || !this.view) {
      return;
    }
    var request = ++this.dataRequest;
    this.showStatus('loading');
    (pending || fetchData(stage.getAttribute('data-src'))).then(function (data) {
      if (request !== self.dataRequest) {
        return;
      }
      self.showStatus('ready');
      self.view.setData(data, oldData ? rolesFrom(oldData, data) : undefined);
    }).catch(function (err) {
      if (request !== self.dataRequest) {
        return;
      }
      console.warn('attesting sets: data not loaded', err);
      self.showStatus('error', 'The attesting set could not be loaded' + (err && err.message ? ': ' + err.message : '.'));
    });
  };

  AttestingSetsPage.prototype.setupScrubber = function () {
    var self = this;
    var scrubber = document.getElementById('as-scrubber');
    var label = document.getElementById('as-scrubber-label');
    if (!scrubber || !this.content) {
      return;
    }
    var epochs = scrubber.getAttribute('data-epochs').split(',').map(function (v) {
      return parseInt(v, 10);
    }).sort(function (a, b) {
      return a - b;
    });
    var current = parseInt(this.content.getAttribute('data-epoch'), 10);
    var position = epochs.indexOf(current);
    scrubber.value = position >= 0 ? position : epochs.length - 1;
    var showLabel = function () {
      label.textContent = 'epoch ' + epochs[scrubber.value];
    };
    showLabel();
    scrubber.addEventListener('input', showLabel);
    scrubber.addEventListener('change', function () {
      var viewQuery = self.content.getAttribute('data-view-query');
      self.loadEpoch('/validators/attesting_sets?epoch=' + epochs[scrubber.value] + (viewQuery ? '&' + viewQuery : ''), true);
    });
  };

  AttestingSetsPage.prototype.fetchPage = function (url) {
    return fetch(url, { credentials: 'same-origin' }).then(function (res) {
      if (!res.ok) {
        throw new Error('HTTP ' + res.status);
      }
      return res.text();
    }).then(function (text) {
      return new DOMParser().parseFromString(text, 'text/html');
    });
  };

  AttestingSetsPage.prototype.loadEpoch = function (url, push) {
    var self = this;
    if (this.loading || !this.content) {
      return;
    }
    var epoch = epochOfUrl(url);
    this.loading = true;
    this.content.classList.add('as-loading');
    var pendingData = isNaN(epoch) ? null : fetchData('/validators/attesting_sets/data?epoch=' + epoch);
    if (pendingData) {
      pendingData.catch(function () {});
    }
    this.fetchPage(url).then(function (doc) {
      var next = doc.getElementById('attesting-sets-content');
      if (!next) {
        throw new Error('no content');
      }
      var oldStage = document.getElementById('as-stage');
      var newStage = next.querySelector('#as-stage');
      var oldData = self.view ? self.view.data : null;
      var keepStage = oldStage && newStage && self.view;
      if (keepStage) {
        oldStage.setAttribute('data-src', newStage.getAttribute('data-src'));
        oldStage.querySelector('.as-overlay-tl').innerHTML = newStage.querySelector('.as-overlay-tl').innerHTML;
        oldStage.querySelector('#as-canvas').setAttribute('aria-label', newStage.querySelector('#as-canvas').getAttribute('aria-label'));
        oldStage.querySelector('#as-replay').disabled = newStage.querySelector('#as-replay').disabled;
        newStage.parentNode.replaceChild(oldStage, newStage);
      } else if (self.view) {
        self.view.destroy();
        self.view = null;
      }
      self.content.parentNode.replaceChild(next, self.content);
      self.content = next;
      self.setupScrubber();
      if (push) {
        history.pushState({ url: url }, '', url);
      }
      if (window.explorer && window.explorer.initControls) {
        window.explorer.initControls();
      }
      if (keepStage) {
        self.loadData(pendingData || undefined, oldData);
      } else {
        self.setupView();
      }
    }).catch(function () {
      window.location.href = url;
    }).finally(function () {
      self.loading = false;
      if (self.content) {
        self.content.classList.remove('as-loading');
      }
    });
  };

  AttestingSetsPage.prototype.loadMembers = function (url, push) {
    var self = this;
    var members = document.getElementById('as-members');
    if (!members) {
      window.location.href = url;
      return;
    }
    members.classList.add('as-loading');
    this.fetchPage(url).then(function (doc) {
      var next = doc.getElementById('as-members');
      var nextContent = doc.getElementById('attesting-sets-content');
      if (!next || !nextContent) {
        throw new Error('no members');
      }
      members.parentNode.replaceChild(next, members);
      if (self.content) {
        self.content.setAttribute('data-view-query', nextContent.getAttribute('data-view-query') || '');
        self.content.querySelectorAll('.as-epoch-bar').forEach(function (bar) {
          var nextBar = nextContent.querySelector('.as-epoch-bar');
          if (nextBar) {
            bar.parentNode.replaceChild(nextBar, bar);
          }
        });
        self.setupScrubber();
      }
      if (push) {
        history.pushState({ url: url }, '', url);
      }
      if (window.explorer && window.explorer.initControls) {
        window.explorer.initControls();
      }
    }).catch(function () {
      window.location.href = url;
    });
  };

  function rolesFrom(oldData, data) {
    if (!oldData) {
      return null;
    }
    var map = new Map();
    for (var i = 0; i < oldData.count; i++) {
      map.set(oldData.indices[i], oldData.roles[i]);
    }
    var roles = new Uint8Array(data.count);
    for (var j = 0; j < data.count; j++) {
      roles[j] = map.has(data.indices[j]) ? map.get(data.indices[j]) : ROLE_UNKNOWN;
      if (roles[j] === ROLE_UNKNOWN && data.roles[j] !== ROLE_CORE && data.roles[j] !== ROLE_ORBIT) {
        roles[j] = data.roles[j];
      }
    }
    return roles;
  }

  window.DoraOrbitView = OrbitView;
  window.DoraOrbitView.normalizeData = normalizeData;

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', function () {
      new AttestingSetsPage();
    });
  } else {
    new AttestingSetsPage();
  }
})();
