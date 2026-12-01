/* Canopy AAA Isometric Kyoto-Workshop Architectural Diorama
 * Pure HTML5 2D Canvas, zero external CDNs, HiDPI sharp, 60fps with IntersectionObserver pause.
 * Painterly sunlit / morning / lantern-night courtyard with cast ground shadows,
 * reflective animated koi pond, raked karesansui stone paths, swaying maples & pines,
 * drifting blossom petals, and bespoke wooden Kyoto workshop pavilions per space.
 */
(function () {
  'use strict';

  const PALETTES = {
    golden: {
      skyTop: '#efe2c8',
      skyBot: '#f6efe0',
      groundTop: '#d7cdb6',
      groundMoss: '#8ea07a',
      groundMossHi: '#a4b58d',
      terraceLeft: '#9c927d',
      terraceRight: '#7e7563',
      gravel: '#e8e0cf',
      gravelRake: 'rgba(130, 118, 96, 0.22)',
      waterDeep: '#567a7e',
      waterMid: '#6f9799',
      waterGlint: 'rgba(255, 241, 206, 0.52)',
      shadow: 'rgba(42, 34, 24, 0.22)',
      roofTop: '#4a535a',
      roofShade: '#363e45',
      roofRidge: '#b78946',
      wallLit: '#ede3ce',
      wallShade: '#cfc2a8',
      timber: '#5c4330',
      shojiOff: '#f4ebd8',
      shojiGlow: '#ffcf76',
      lanternGlow: 'rgba(255, 198, 102, 0.34)',
      mapleA: '#b84c35',
      mapleB: '#cc6443',
      pineA: '#3e5e49',
      pineB: '#53775d',
      petal: 'rgba(244, 196, 198, 0.85)',
      plaqueBg: 'rgba(247, 244, 238, 0.92)',
      plaqueBorder: 'rgba(26, 30, 28, 0.22)',
      plaqueInk: '#1a1e1c',
      plaqueSub: '#5e6661',
      sunWash: 'rgba(255, 214, 146, 0.16)',
    },
    morning: {
      skyTop: '#dde7ea',
      skyBot: '#f3f2ec',
      groundTop: '#d9d8ce',
      groundMoss: '#7c9979',
      groundMossHi: '#96b18f',
      terraceLeft: '#999a93',
      terraceRight: '#787b75',
      gravel: '#ecebe4',
      gravelRake: 'rgba(116, 122, 116, 0.18)',
      waterDeep: '#4e7888',
      waterMid: '#6d99a8',
      waterGlint: 'rgba(255, 255, 255, 0.56)',
      shadow: 'rgba(30, 42, 46, 0.17)',
      roofTop: '#46545f',
      roofShade: '#323f49',
      roofRidge: '#9c865e',
      wallLit: '#f2efe6',
      wallShade: '#d5d0c4',
      timber: '#5a4636',
      shojiOff: '#f7f5ee',
      shojiGlow: '#ffe09b',
      lanternGlow: 'rgba(255, 224, 152, 0.22)',
      mapleA: '#bc523f',
      mapleB: '#d16c56',
      pineA: '#3b614e',
      pineB: '#4f7a62',
      petal: 'rgba(246, 206, 210, 0.84)',
      plaqueBg: 'rgba(247, 247, 243, 0.92)',
      plaqueBorder: 'rgba(26, 30, 28, 0.18)',
      plaqueInk: '#1a1e1c',
      plaqueSub: '#5a6561',
      sunWash: 'rgba(255, 252, 236, 0.14)',
    },
    night: {
      skyTop: '#111822',
      skyBot: '#1b2634',
      groundTop: '#26313a',
      groundMoss: '#2a4139',
      groundMossHi: '#345046',
      terraceLeft: '#1d262f',
      terraceRight: '#151c24',
      gravel: '#2d3740',
      gravelRake: 'rgba(166, 192, 212, 0.10)',
      waterDeep: '#162836',
      waterMid: '#213a4d',
      waterGlint: 'rgba(196, 224, 244, 0.34)',
      shadow: 'rgba(4, 8, 14, 0.42)',
      roofTop: '#283645',
      roofShade: '#1c2632',
      roofRidge: '#c59c58',
      wallLit: '#3a4249',
      wallShade: '#2b3238',
      timber: '#3c2e24',
      shojiOff: '#5c5548',
      shojiGlow: '#ffbe62',
      lanternGlow: 'rgba(255, 186, 88, 0.54)',
      mapleA: '#7a332d',
      mapleB: '#934138',
      pineA: '#1e3a32',
      pineB: '#2a4d42',
      petal: 'rgba(232, 188, 196, 0.62)',
      plaqueBg: 'rgba(20, 25, 32, 0.90)',
      plaqueBorder: 'rgba(236, 233, 226, 0.22)',
      plaqueInk: '#ece9e2',
      plaqueSub: '#9ca8a4',
      sunWash: 'rgba(110, 152, 206, 0.08)',
    },
  };

  const STATUS_COLORS = {
    working: '#dfa042',
    done: '#2d8b68',
    blocked: '#c84532',
    idle: '#7a847e',
  };

  const NOREN_COLORS = {
    'timber-hall': '#325175',
    library: '#6d4436',
    'ledger-house': '#385c4b',
    'tea-house': '#7d5b34',
    atelier: '#4c4f69',
    gatehouse: '#5c4938',
  };

  // Curated courtyard positions framing the reflective koi pond with generous breathing room
  const COURTYARD_SLOTS = [
    { gx: -1.55, gy: -1.45 },
    { gx: 0.72, gy: -1.55 },
    { gx: -1.85, gy: 0.32 },
    { gx: 1.92, gy: -0.05 },
    { gx: -0.45, gy: 1.65 },
    { gx: 1.45, gy: 1.55 },
    { gx: -0.25, gy: -0.45 },
    { gx: -2.05, gy: -2.25 },
    { gx: 1.75, gy: -2.15 },
  ];

  const TREES = [
    { gx: -2.75, gy: -1.75, kind: 'maple', scale: 1.1 },
    { gx: -2.55, gy: 1.55, kind: 'pine', scale: 1.05 },
    { gx: 2.65, gy: -1.35, kind: 'maple', scale: 1.05 },
    { gx: 2.72, gy: 0.92, kind: 'pine', scale: 1.08 },
    { gx: -0.55, gy: -2.55, kind: 'pine', scale: 0.92 },
    { gx: 0.62, gy: 2.45, kind: 'maple', scale: 0.92 },
  ];

  const LANTERNS = [
    { gx: -0.58, gy: -0.62 },
    { gx: 0.92, gy: -0.58 },
    { gx: 0.85, gy: 0.78 },
    { gx: -0.82, gy: 0.92 },
  ];

  class KyotoFloorCanvas {
    constructor(canvas, opts) {
      this.canvas = canvas;
      this.ctx = canvas.getContext('2d');
      this.onSelectRepo = (opts && opts.onSelectRepo) || function () {};
      this.repos = [];
      this.selectedRepoId = null;
      this.hoveredRepoId = null;
      this.lighting = 'golden';

      this.camX = 0;
      this.camY = -12;
      this.targetCamX = 0;
      this.targetCamY = -12;
      this.zoom = 1.0;
      this.targetZoom = 1.0;

      this.isDragging = false;
      this.dragMoved = false;
      this.dragStartX = 0;
      this.dragStartY = 0;
      this.camStartX = 0;
      this.camStartY = 0;

      this.hitBoxes = [];
      this.width = 640;
      this.height = 480;
      this.dpr = Math.min(window.devicePixelRatio || 1, 2);
      this.isVisible = false;
      this.rafId = null;
      this.t = 0;
      this.lastFrame = 0;

      this.petals = [];
      for (let i = 0; i < 26; i++) {
        this.petals.push({
          x: Math.random(),
          y: Math.random(),
          vx: 0.008 + Math.random() * 0.012,
          vy: 0.014 + Math.random() * 0.016,
          phase: Math.random() * Math.PI * 2,
          size: 2.2 + Math.random() * 2.4,
        });
      }

      this.koi = [
        { phase: 0.4, speed: 0.34, rx: 0.44, ry: 0.28, color: '#cf5338' },
        { phase: 2.6, speed: 0.27, rx: 0.32, ry: 0.20, color: '#f3ede0' },
        { phase: 4.5, speed: 0.31, rx: 0.38, ry: 0.24, color: '#df913b' },
      ];

      this._bindEvents();
      this._observeVisibility();
      this.resize();
    }

    setRepos(repos) {
      this.repos = Array.isArray(repos) ? repos : [];
      if (!this.selectedRepoId && this.repos.length > 0) {
        this.selectedRepoId = this.repos[0].id;
      }
      this.renderOnce();
    }

    setSelectedRepo(repoId) {
      this.selectedRepoId = repoId;
      this.renderOnce();
    }

    setLighting(mode) {
      if (PALETTES[mode]) {
        this.lighting = mode;
        this.renderOnce();
      }
    }

    zoomBy(factor) {
      this.targetZoom = Math.max(0.62, Math.min(2.1, this.targetZoom * factor));
      this._ensureLoop();
    }

    resetCamera() {
      this.targetCamX = 0;
      this.targetCamY = -12;
      this.targetZoom = 1.0;
      this._ensureLoop();
    }

    resize() {
      const rect = this.canvas.parentElement
        ? this.canvas.parentElement.getBoundingClientRect()
        : this.canvas.getBoundingClientRect();
      if (rect.width < 10 || rect.height < 10) return;
      this.width = Math.round(rect.width);
      this.height = Math.round(rect.height);
      this.dpr = Math.min(window.devicePixelRatio || 1, 2);
      this.canvas.width = Math.round(this.width * this.dpr);
      this.canvas.height = Math.round(this.height * this.dpr);
      this.renderOnce();
    }

    iso(gx, gy, gz) {
      const tileW = Math.min(this.width, this.height) * 0.126 * this.zoom;
      const tileH = tileW * 0.5;
      const sx = this.width * 0.5 + this.camX + (gx - gy) * tileW;
      const sy = this.height * 0.48 + this.camY + (gx + gy) * tileH - (gz || 0) * tileW * 0.65;
      return { x: sx, y: sy, s: tileW };
    }

    _observeVisibility() {
      if (typeof IntersectionObserver !== 'undefined') {
        const io = new IntersectionObserver(
          (entries) => {
            const visible = entries.some((e) => e.isIntersecting && e.intersectionRatio > 0.02);
            this.isVisible = visible;
            if (visible) {
              this.resize();
              this._ensureLoop();
            } else {
              this._stopLoop();
            }
          },
          { threshold: [0, 0.05] }
        );
        io.observe(this.canvas);
      } else {
        this.isVisible = true;
      }

      document.addEventListener('visibilitychange', () => {
        if (document.hidden) {
          this._stopLoop();
        } else if (this.isVisible) {
          this._ensureLoop();
        }
      });

      window.addEventListener('resize', () => this.resize());
    }

    _ensureLoop() {
      if (this.rafId !== null || document.hidden) return;
      this.lastFrame = performance.now();
      const tick = (now) => {
        if (!this.isVisible || document.hidden) {
          this.rafId = null;
          return;
        }
        const dt = Math.min(0.05, Math.max(0.001, (now - this.lastFrame) / 1000));
        this.lastFrame = now;
        this.t += dt;
        this.camX += (this.targetCamX - this.camX) * 0.16;
        this.camY += (this.targetCamY - this.camY) * 0.16;
        this.zoom += (this.targetZoom - this.zoom) * 0.16;
        this.renderOnce();
        this.rafId = requestAnimationFrame(tick);
      };
      this.rafId = requestAnimationFrame(tick);
    }

    _stopLoop() {
      if (this.rafId !== null) {
        cancelAnimationFrame(this.rafId);
        this.rafId = null;
      }
    }

    _bindEvents() {
      const c = this.canvas;
      c.addEventListener('pointerdown', (e) => {
        this.isDragging = true;
        this.dragMoved = false;
        this.dragStartX = e.clientX;
        this.dragStartY = e.clientY;
        this.camStartX = this.targetCamX;
        this.camStartY = this.targetCamY;
        c.classList.add('is-dragging');
        c.setPointerCapture(e.pointerId);
      });

      c.addEventListener('pointermove', (e) => {
        const rect = c.getBoundingClientRect();
        const px = e.clientX - rect.left;
        const py = e.clientY - rect.top;
        if (this.isDragging) {
          const dx = e.clientX - this.dragStartX;
          const dy = e.clientY - this.dragStartY;
          if (Math.hypot(dx, dy) > 4) this.dragMoved = true;
          this.targetCamX = Math.max(-360, Math.min(360, this.camStartX + dx));
          this.targetCamY = Math.max(-240, Math.min(240, this.camStartY + dy));
          this._ensureLoop();
          return;
        }
        const hit = this._hitTest(px, py);
        const nextHover = hit ? hit.id : null;
        if (nextHover !== this.hoveredRepoId) {
          this.hoveredRepoId = nextHover;
          c.classList.toggle('is-hovering', Boolean(hit));
          this.renderOnce();
        }
      });

      c.addEventListener('pointerup', (e) => {
        if (!this.isDragging) return;
        this.isDragging = false;
        c.classList.remove('is-dragging');
        if (!this.dragMoved) {
          const rect = c.getBoundingClientRect();
          const hit = this._hitTest(e.clientX - rect.left, e.clientY - rect.top);
          if (hit) {
            this.selectedRepoId = hit.id;
            this.onSelectRepo(hit);
            this.renderOnce();
          }
        }
      });

      c.addEventListener(
        'wheel',
        (e) => {
          e.preventDefault();
          this.zoomBy(e.deltaY < 0 ? 1.09 : 0.92);
        },
        { passive: false }
      );
    }

    _hitTest(px, py) {
      for (let i = this.hitBoxes.length - 1; i >= 0; i--) {
        const b = this.hitBoxes[i];
        if (px >= b.x && px <= b.x + b.w && py >= b.y && py <= b.y + b.h) {
          return b.repo;
        }
      }
      return null;
    }

    _poly(pts, fill, stroke, lineWidth) {
      const ctx = this.ctx;
      ctx.beginPath();
      ctx.moveTo(pts[0].x, pts[0].y);
      for (let i = 1; i < pts.length; i++) ctx.lineTo(pts[i].x, pts[i].y);
      ctx.closePath();
      if (fill) {
        ctx.fillStyle = fill;
        ctx.fill();
      }
      if (stroke) {
        ctx.strokeStyle = stroke;
        ctx.lineWidth = lineWidth || 1;
        ctx.stroke();
      }
    }

    _drawTerrace(pal) {
      const ctx = this.ctx;
      const R = 3.35;
      const depth = 0.42;

      const pN = this.iso(-R, -R, 0);
      const pE = this.iso(R, -R, 0);
      const pS = this.iso(R, R, 0);
      const pW = this.iso(-R, R, 0);
      const pE2 = this.iso(R, -R, -depth);
      const pS2 = this.iso(R, R, -depth);
      const pW2 = this.iso(-R, R, -depth);

      // Grounding ambient shadow under floating diorama slab
      ctx.save();
      ctx.fillStyle = pal.shadow;
      ctx.beginPath();
      ctx.ellipse(
        (pN.x + pS.x) * 0.5,
        pS2.y - (pS.y - pN.y) * 0.14,
        (pE.x - pW.x) * 0.48,
        (pS.y - pN.y) * 0.42,
        0,
        0,
        Math.PI * 2
      );
      ctx.fill();
      ctx.restore();

      // Retaining stone sides
      this._poly([pW, pS, pS2, pW2], pal.terraceLeft);
      this._poly([pS, pE, pE2, pS2], pal.terraceRight);

      // Main moss & courtyard slab
      const grad = ctx.createLinearGradient(pN.x, pN.y, pS.x, pS.y);
      grad.addColorStop(0, pal.groundMossHi);
      grad.addColorStop(0.55, pal.groundMoss);
      grad.addColorStop(1, pal.groundTop);
      this._poly([pN, pE, pS, pW], grad, 'rgba(0,0,0,0.08)', 1);

      // Inner raked karesansui gravel courtyard
      const G = 2.45;
      const gN = this.iso(-G, -G, 0.01);
      const gE = this.iso(G, -G, 0.01);
      const gS = this.iso(G, G, 0.01);
      const gW = this.iso(-G, G, 0.01);
      this._poly([gN, gE, gS, gW], pal.gravel, pal.gravelRake, 1);

      // Subtle raked sand lines
      ctx.save();
      ctx.strokeStyle = pal.gravelRake;
      ctx.lineWidth = 1;
      for (let i = -2.2; i <= 2.2; i += 0.36) {
        const a = this.iso(-2.35, i, 0.012);
        const b = this.iso(2.35, i, 0.012);
        ctx.beginPath();
        ctx.moveTo(a.x, a.y);
        ctx.lineTo(b.x, b.y);
        ctx.stroke();
      }
      ctx.restore();

      // Stepping flagstones along main diagonal
      for (let k = -1.7; k <= 1.7; k += 0.48) {
        const c = this.iso(k, -0.3 + Math.sin(k * 1.4) * 0.25, 0.02);
        ctx.fillStyle = pal.terraceLeft;
        ctx.globalAlpha = 0.42;
        ctx.beginPath();
        ctx.ellipse(c.x, c.y, c.s * 0.14, c.s * 0.075, 0, 0, Math.PI * 2);
        ctx.fill();
      }
      ctx.globalAlpha = 1;
    }

    _drawPond(pal) {
      const ctx = this.ctx;
      const center = this.iso(0.18, 0.12, 0.015);
      const rx = center.s * 1.18;
      const ry = center.s * 0.64;

      // Stone pond basin rim
      ctx.save();
      ctx.beginPath();
      ctx.ellipse(center.x, center.y, rx * 1.08, ry * 1.1, -0.18, 0, Math.PI * 2);
      ctx.fillStyle = pal.terraceLeft;
      ctx.fill();

      // Deep reflective water fill
      const wGrad = ctx.createRadialGradient(
        center.x - rx * 0.22,
        center.y - ry * 0.2,
        rx * 0.08,
        center.x,
        center.y,
        rx
      );
      wGrad.addColorStop(0, pal.waterMid);
      wGrad.addColorStop(1, pal.waterDeep);
      ctx.beginPath();
      ctx.ellipse(center.x, center.y, rx, ry, -0.18, 0, Math.PI * 2);
      ctx.fillStyle = wGrad;
      ctx.fill();

      // Clip to water surface for koi + animated ripples
      ctx.clip();

      // Koi silhouettes gently circling
      for (const f of this.koi) {
        const ang = this.t * f.speed + f.phase;
        const fx = center.x + Math.cos(ang) * rx * f.rx;
        const fy = center.y + Math.sin(ang) * ry * f.ry;
        const heading = Math.atan2(Math.cos(ang) * ry * f.ry, -Math.sin(ang) * rx * f.rx);
        ctx.save();
        ctx.translate(fx, fy);
        ctx.rotate(heading);
        ctx.fillStyle = f.color;
        ctx.globalAlpha = 0.85;
        ctx.beginPath();
        ctx.ellipse(0, 0, Math.max(4, center.s * 0.09), Math.max(2, center.s * 0.036), 0, 0, Math.PI * 2);
        ctx.fill();
        ctx.restore();
      }

      // Layered sinusoidal specular ripples
      ctx.strokeStyle = pal.waterGlint;
      ctx.lineWidth = 1.1;
      for (let r = 0; r < 5; r++) {
        const prog = ((this.t * 0.26 + r * 0.2) % 1);
        const radX = rx * (0.14 + prog * 0.68);
        const radY = ry * (0.14 + prog * 0.68);
        ctx.globalAlpha = (1 - prog) * 0.55;
        ctx.beginPath();
        ctx.ellipse(
          center.x + Math.sin(r * 2.1) * rx * 0.22,
          center.y + Math.cos(r * 1.7) * ry * 0.18,
          radX,
          radY,
          -0.18,
          0,
          Math.PI * 2
        );
        ctx.stroke();
      }
      ctx.restore();

      // Cedar garden footbridge spanning top-left edge of pond
      const b1 = this.iso(-0.42, -0.18, 0.06);
      const b2 = this.iso(0.02, -0.36, 0.12);
      const b3 = this.iso(0.24, -0.12, 0.12);
      const b4 = this.iso(-0.20, 0.06, 0.06);
      this._poly([b1, b2, b3, b4], pal.timber, 'rgba(0,0,0,0.2)', 1);
    }

    _drawTree(tree, pal) {
      const ctx = this.ctx;
      const sway = Math.sin(this.t * 1.15 + tree.gx * 2.1) * 2.2;
      const base = this.iso(tree.gx, tree.gy, 0.02);
      const s = base.s * 0.42 * tree.scale;

      // Directional 35-deg ground shadow
      ctx.save();
      ctx.fillStyle = pal.shadow;
      ctx.beginPath();
      ctx.ellipse(base.x + s * 0.48, base.y + s * 0.14, s * 0.78, s * 0.36, 0.12, 0, Math.PI * 2);
      ctx.fill();

      // Trunk
      ctx.strokeStyle = pal.timber;
      ctx.lineWidth = Math.max(2.2, s * 0.14);
      ctx.lineCap = 'round';
      ctx.beginPath();
      ctx.moveTo(base.x, base.y);
      ctx.quadraticCurveTo(base.x + sway * 0.3, base.y - s * 0.55, base.x + sway * 0.6, base.y - s * 1.05);
      ctx.stroke();

      // Layered painterly foliage clusters
      const cA = tree.kind === 'maple' ? pal.mapleA : pal.pineA;
      const cB = tree.kind === 'maple' ? pal.mapleB : pal.pineB;
      const puffs =
        tree.kind === 'maple'
          ? [
              { dx: -0.42, dy: -1.05, r: 0.54, c: cA },
              { dx: 0.38, dy: -0.96, r: 0.48, c: cA },
              { dx: 0.02, dy: -1.36, r: 0.58, c: cB },
              { dx: -0.18, dy: -1.16, r: 0.42, c: cB },
            ]
          : [
              { dx: 0.0, dy: -0.82, r: 0.58, c: cA },
              { dx: -0.25, dy: -1.14, r: 0.46, c: cA },
              { dx: 0.24, dy: -1.18, r: 0.44, c: cB },
              { dx: 0.0, dy: -1.48, r: 0.38, c: cB },
            ];

      for (const pf of puffs) {
        ctx.fillStyle = pf.c;
        ctx.beginPath();
        ctx.ellipse(
          base.x + pf.dx * s + sway,
          base.y + pf.dy * s,
          pf.r * s,
          pf.r * s * 0.66,
          0,
          0,
          Math.PI * 2
        );
        ctx.fill();
      }
      ctx.restore();
    }

    _drawLantern(l, pal) {
      const ctx = this.ctx;
      const p = this.iso(l.gx, l.gy, 0.02);
      const s = p.s * 0.13;

      // Ground shadow
      ctx.fillStyle = pal.shadow;
      ctx.beginPath();
      ctx.ellipse(p.x + s * 0.7, p.y + s * 0.15, s * 0.85, s * 0.4, 0, 0, Math.PI * 2);
      ctx.fill();

      // Stone pillar & cap
      ctx.fillStyle = pal.terraceLeft;
      ctx.fillRect(p.x - s * 0.22, p.y - s * 1.45, s * 0.44, s * 1.45);
      ctx.fillStyle = pal.roofTop;
      ctx.beginPath();
      ctx.moveTo(p.x - s * 0.75, p.y - s * 1.45);
      ctx.lineTo(p.x, p.y - s * 2.05);
      ctx.lineTo(p.x + s * 0.75, p.y - s * 1.45);
      ctx.closePath();
      ctx.fill();

      // Warm volumetric glow halo
      const pulse = 0.88 + Math.sin(this.t * 2.2 + l.gx * 3) * 0.12;
      const g = ctx.createRadialGradient(p.x, p.y - s * 1.2, 1, p.x, p.y - s * 1.2, s * 3.1 * pulse);
      g.addColorStop(0, pal.shojiGlow);
      g.addColorStop(0.35, pal.lanternGlow);
      g.addColorStop(1, 'rgba(255, 190, 90, 0)');
      ctx.fillStyle = g;
      ctx.beginPath();
      ctx.arc(p.x, p.y - s * 1.2, s * 3.1 * pulse, 0, Math.PI * 2);
      ctx.fill();
    }

    _drawPavilion(repo, slot, pal) {
      const ctx = this.ctx;
      const gx = slot.gx;
      const gy = slot.gy;
      const isSel = this.selectedRepoId === repo.id;
      const isHov = this.hoveredRepoId === repo.id;
      const lift = isSel ? 0.08 : isHov ? 0.04 : 0;

      const hw = 0.46;
      const hd = 0.42;
      const plinthH = 0.12;
      const wallH = 0.56;
      const roofPeak = 0.96;

      // Cast directional ground shadow (35 deg sun)
      const sh0 = this.iso(gx - hw + 0.22, gy + hd + 0.12, 0.015);
      const sh1 = this.iso(gx + hw + 0.48, gy + hd + 0.12, 0.015);
      const sh2 = this.iso(gx + hw + 0.48, gy - hd + 0.18, 0.015);
      const sh3 = this.iso(gx - hw + 0.12, gy - hd + 0.10, 0.015);
      this._poly([sh0, sh1, sh2, sh3], pal.shadow);

      // Selection ground ring
      if (isSel || isHov) {
        const ringPad = 0.58;
        const rN = this.iso(gx - ringPad, gy - ringPad, 0.02);
        const rE = this.iso(gx + ringPad, gy - ringPad, 0.02);
        const rS = this.iso(gx + ringPad, gy + ringPad, 0.02);
        const rW = this.iso(gx - ringPad, gy + ringPad, 0.02);
        this._poly(
          [rN, rE, rS, rW],
          isSel ? 'rgba(45, 83, 143, 0.12)' : 'rgba(26, 30, 28, 0.05)',
          isSel ? '#2d538f' : pal.plaqueBorder,
          isSel ? 1.8 : 1
        );
      }

      // 1. Stone masonry plinth & cedar veranda
      const pN = this.iso(gx - hw, gy - hd, lift + plinthH);
      const pE = this.iso(gx + hw, gy - hd, lift + plinthH);
      const pS = this.iso(gx + hw, gy + hd, lift + plinthH);
      const pW = this.iso(gx - hw, gy + hd, lift + plinthH);
      const bE = this.iso(gx + hw, gy - hd, lift);
      const bS = this.iso(gx + hw, gy + hd, lift);
      const bW = this.iso(gx - hw, gy + hd, lift);
      this._poly([pW, pS, bS, bW], pal.terraceLeft);
      this._poly([pS, pE, bE, bS], pal.terraceRight);
      this._poly([pN, pE, pS, pW], pal.timber);

      // 2. Pavilion timber & shoji walls (slightly inset from veranda)
      const iw = hw * 0.78;
      const id = hd * 0.78;
      const wE0 = this.iso(gx + iw, gy - id, lift + plinthH);
      const wS0 = this.iso(gx + iw, gy + id, lift + plinthH);
      const wW0 = this.iso(gx - iw, gy + id, lift + plinthH);
      const wE1 = this.iso(gx + iw, gy - id, lift + plinthH + wallH);
      const wS1 = this.iso(gx + iw, gy + id, lift + plinthH + wallH);
      const wW1 = this.iso(gx - iw, gy + id, lift + plinthH + wallH);

      // Left wall (sunlit) & right wall (shaded)
      this._poly([wW0, wS0, wS1, wW1], pal.wallLit, pal.timber, 1.3);
      this._poly([wS0, wE0, wE1, wS1], pal.wallShade, pal.timber, 1.3);

      // Glowing shoji paper window panels + shoji timber lattice when agent is working or in lantern night
      const isLit = repo.status === 'working' || this.lighting === 'night';
      const shojiColor = isLit ? pal.shojiGlow : pal.shojiOff;
      const shL0 = this.iso(gx - iw * 0.56, gy + id + 0.01, lift + plinthH + 0.11);
      const shL1 = this.iso(gx + iw * 0.56, gy + id + 0.01, lift + plinthH + 0.11);
      const shL2 = this.iso(gx + iw * 0.56, gy + id + 0.01, lift + plinthH + wallH - 0.1);
      const shL3 = this.iso(gx - iw * 0.56, gy + id + 0.01, lift + plinthH + wallH - 0.1);
      this._poly([shL0, shL1, shL2, shL3], shojiColor, pal.timber, 1.0);

      // Subtle shoji timber muntins
      ctx.save();
      ctx.strokeStyle = pal.timber;
      ctx.globalAlpha = 0.45;
      ctx.lineWidth = 0.8;
      for (const f of [0.33, 0.67]) {
        const vx0 = shL0.x + (shL1.x - shL0.x) * f;
        const vy0 = shL0.y + (shL1.y - shL0.y) * f;
        const vx1 = shL3.x + (shL2.x - shL3.x) * f;
        const vy1 = shL3.y + (shL2.y - shL3.y) * f;
        ctx.beginPath();
        ctx.moveTo(vx0, vy0);
        ctx.lineTo(vx1, vy1);
        ctx.stroke();
      }
      const hm0x = (shL0.x + shL3.x) * 0.5;
      const hm0y = (shL0.y + shL3.y) * 0.5;
      const hm1x = (shL1.x + shL2.x) * 0.5;
      const hm1y = (shL1.y + shL2.y) * 0.5;
      ctx.beginPath();
      ctx.moveTo(hm0x, hm0y);
      ctx.lineTo(hm1x, hm1y);
      ctx.stroke();
      ctx.restore();

      // Hanging cloth noren banner on right veranda face
      const norenCol = NOREN_COLORS[repo.pavilion] || '#325175';
      const n0 = this.iso(gx + iw + 0.01, gy - id * 0.35, lift + plinthH + wallH - 0.06);
      const n1 = this.iso(gx + iw + 0.01, gy + id * 0.35, lift + plinthH + wallH - 0.06);
      const n2 = this.iso(gx + iw + 0.01, gy + id * 0.35, lift + plinthH + wallH - 0.28);
      const n3 = this.iso(gx + iw + 0.01, gy - id * 0.35, lift + plinthH + wallH - 0.28);
      this._poly([n0, n1, n2, n3], norenCol);

      // 3. Curved Japanese kawara-tile hip roof with deep eaves
      const ew = hw * 1.18;
      const ed = hd * 1.18;
      const eaveZ = lift + plinthH + wallH - 0.03;
      const rN = this.iso(gx - ew, gy - ed, eaveZ);
      const rE = this.iso(gx + ew, gy - ed, eaveZ);
      const rS = this.iso(gx + ew, gy + ed, eaveZ);
      const rW = this.iso(gx - ew, gy + ed, eaveZ);
      const ridgeA = this.iso(gx - ew * 0.32, gy, lift + plinthH + roofPeak);
      const ridgeB = this.iso(gx + ew * 0.32, gy, lift + plinthH + roofPeak);

      // Roof planes (back-to-front)
      this._poly([rN, rE, ridgeB, ridgeA], pal.roofTop, 'rgba(0,0,0,0.16)', 0.9);
      this._poly([rN, rW, ridgeA], pal.roofTop, 'rgba(0,0,0,0.16)', 0.9);
      this._poly([rW, rS, ridgeB, ridgeA], pal.roofTop, 'rgba(0,0,0,0.2)', 1);
      this._poly([rS, rE, ridgeB], pal.roofShade, 'rgba(0,0,0,0.22)', 1);

      // Brass ridge beam cap
      ctx.save();
      ctx.strokeStyle = pal.roofRidge;
      ctx.lineWidth = Math.max(2, rS.s * 0.04);
      ctx.lineCap = 'round';
      ctx.beginPath();
      ctx.moveTo(ridgeA.x, ridgeA.y);
      ctx.lineTo(ridgeB.x, ridgeB.y);
      ctx.stroke();
      ctx.restore();

      // 4. Live architectural status beacon above ridge
      const beaconPos = this.iso(gx, gy, lift + plinthH + roofPeak + 0.22);
      const stCol = STATUS_COLORS[repo.status] || STATUS_COLORS.idle;
      const pulse = repo.status === 'working' || repo.status === 'blocked'
        ? 1 + Math.sin(this.t * 3.1 + gx) * 0.28
        : 1;

      if (repo.status === 'working' || repo.status === 'blocked') {
        ctx.save();
        ctx.strokeStyle = stCol;
        ctx.globalAlpha = 0.42;
        ctx.lineWidth = 1.4;
        ctx.beginPath();
        ctx.arc(beaconPos.x, beaconPos.y, 7.5 * pulse, 0, Math.PI * 2);
        ctx.stroke();
        ctx.restore();
      }

      ctx.fillStyle = stCol;
      ctx.beginPath();
      ctx.arc(beaconPos.x, beaconPos.y, 4.2, 0, Math.PI * 2);
      ctx.fill();

      // 5. Queue Vignelli typographic plaque for top overlay pass (zero occlusion!)
      const labelAnchor = this.iso(gx, gy, lift + plinthH + roofPeak + 0.42);
      const subText = repo.active_agents > 0 ? `${repo.branch} · ${repo.active_agents} active` : repo.branch;
      this._pendingPlaques.push({
        repo,
        anchor: labelAnchor,
        stCol,
        isSel,
        subText,
        bounds: {
          topY: Math.min(ridgeA.y, ridgeB.y) - 22,
          botY: bS.y + 8,
          leftX: rW.x - 8,
          rightX: rE.x + 8,
        },
      });
    }

    _drawPlaqueOverlay(pal) {
      const ctx = this.ctx;
      for (const pq of this._pendingPlaques) {
        const { repo, anchor, stCol, isSel, subText, bounds } = pq;
        ctx.save();
        ctx.font = '600 11.5px Georgia, serif';
        const titleW = ctx.measureText(repo.id).width;
        ctx.font = '500 9.5px ui-monospace, Menlo, monospace';
        const subW = ctx.measureText(subText).width;
        const boxW = Math.max(titleW, subW) + 18;
        const boxH = 31;
        const bx = Math.round(anchor.x - boxW * 0.5);
        const by = Math.round(anchor.y - boxH - 4);

        ctx.fillStyle = pal.plaqueBg;
        ctx.fillRect(bx, by, boxW, boxH);
        ctx.strokeStyle = isSel ? '#2d538f' : pal.plaqueBorder;
        ctx.lineWidth = isSel ? 1.5 : 1;
        ctx.strokeRect(bx, by, boxW, boxH);
        ctx.fillStyle = stCol;
        ctx.fillRect(bx, by, boxW, 2);

        ctx.fillStyle = pal.plaqueInk;
        ctx.font = '600 11.5px Georgia, serif';
        ctx.textAlign = 'center';
        ctx.fillText(repo.id, anchor.x, by + 13.5);
        ctx.fillStyle = pal.plaqueSub;
        ctx.font = '500 9.5px ui-monospace, Menlo, monospace';
        ctx.fillText(subText, anchor.x, by + 25.5);
        ctx.restore();

        this.hitBoxes.push({
          x: Math.min(bounds.leftX, bx),
          y: Math.min(bounds.topY, by),
          w: Math.max(bounds.rightX, bx + boxW) - Math.min(bounds.leftX, bx),
          h: Math.max(bounds.botY, by + boxH) - Math.min(bounds.topY, by),
          repo,
        });
      }
    }

    _drawPetals(pal) {
      const ctx = this.ctx;
      ctx.save();
      ctx.fillStyle = pal.petal;
      for (const p of this.petals) {
        const px = ((p.x + this.t * p.vx + Math.sin(this.t * 1.4 + p.phase) * 0.015) % 1.08) * this.width - 12;
        const py = ((p.y + this.t * p.vy) % 1.08) * this.height - 12;
        const rot = this.t * 1.6 + p.phase;
        ctx.save();
        ctx.translate(px, py);
        ctx.rotate(rot);
        ctx.beginPath();
        ctx.ellipse(0, 0, p.size, p.size * 0.52, 0, 0, Math.PI * 2);
        ctx.fill();
        ctx.restore();
      }
      ctx.restore();
    }

    renderOnce() {
      const ctx = this.ctx;
      if (!ctx || this.width < 10 || this.height < 10) return;
      const pal = PALETTES[this.lighting] || PALETTES.golden;

      ctx.save();
      ctx.scale(this.dpr, this.dpr);

      // Atmospheric background gradient
      const bg = ctx.createLinearGradient(0, 0, 0, this.height);
      bg.addColorStop(0, pal.skyTop);
      bg.addColorStop(1, pal.skyBot);
      ctx.fillStyle = bg;
      ctx.fillRect(0, 0, this.width, this.height);

      // Warm diagonal sunlight / moonlight atmospheric wash
      const sun = ctx.createRadialGradient(
        this.width * 0.16,
        this.height * 0.12,
        20,
        this.width * 0.32,
        this.height * 0.25,
        this.width * 0.82
      );
      sun.addColorStop(0, pal.sunWash);
      sun.addColorStop(1, 'rgba(255,255,255,0)');
      ctx.fillStyle = sun;
      ctx.fillRect(0, 0, this.width, this.height);

      this._drawTerrace(pal);
      this._drawPond(pal);

      // Depth-sorted architectural & garden render list (back to front by gx + gy)
      this.hitBoxes = [];
      this._pendingPlaques = [];
      const drawables = [];

      for (const tr of TREES) {
        drawables.push({ depth: tr.gx + tr.gy, draw: () => this._drawTree(tr, pal) });
      }
      for (const ln of LANTERNS) {
        drawables.push({ depth: ln.gx + ln.gy, draw: () => this._drawLantern(ln, pal) });
      }
      this.repos.forEach((repo, idx) => {
        const slot = COURTYARD_SLOTS[idx % COURTYARD_SLOTS.length];
        drawables.push({
          depth: slot.gx + slot.gy + 0.05,
          draw: () => this._drawPavilion(repo, slot, pal),
        });
      });

      drawables.sort((a, b) => a.depth - b.depth);
      for (const item of drawables) item.draw();

      this._drawPetals(pal);
      this._drawPlaqueOverlay(pal);
      ctx.restore();
    }
  }

  window.KyotoFloorCanvas = KyotoFloorCanvas;
})();
