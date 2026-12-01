/* ==========================================================================
   skins/factorio.js | Factorio Belt Graph (Live Factory Conveyor Floor)
   Venture pillars run as industrial assemblers / foundries with animated
   conveyor belts (Backlog -> Active -> QA -> Shipped), flashing bottleneck
   alerts, clickable assembler inspection, mobile tap + zoom ergonomics.
   ========================================================================== */

import { escapeHtml } from '../core/bus.js';
import { renderWillowPavilionStrip } from './rooms.js';

const STAGES = [
  { id: 'backlog', label: 'BACKLOG', sub: 'Input Buffer' },
  { id: 'active', label: 'ACTIVE', sub: 'Assembler Mk.3' },
  { id: 'qa', label: 'QA / APPROVALS', sub: 'Verify & Sign-Off' },
  { id: 'shipped', label: 'SHIPPED', sub: 'Logistics Silo' },
];

function drawGear(ctx, cx, cy, outerR, innerR, teeth, angle, fill, stroke) {
  ctx.save();
  ctx.translate(cx, cy);
  ctx.rotate(angle);
  ctx.beginPath();
  for (let i = 0; i < teeth * 2; i++) {
    const r = i % 2 === 0 ? outerR : innerR;
    const a = (i * Math.PI) / teeth;
    const x = Math.cos(a) * r;
    const y = Math.sin(a) * r;
    if (i === 0) ctx.moveTo(x, y);
    else ctx.lineTo(x, y);
  }
  ctx.closePath();
  ctx.fillStyle = fill;
  ctx.fill();
  ctx.strokeStyle = stroke;
  ctx.lineWidth = 1.4;
  ctx.stroke();

  ctx.beginPath();
  ctx.arc(0, 0, innerR * 0.45, 0, Math.PI * 2);
  ctx.fillStyle = '#0f141b';
  ctx.fill();
  ctx.restore();
}

export default {
  id: 'factorio',
  name: 'Factorio',
  shortName: 'Factory',
  icon: '⚙',
  description: 'Interactive conveyor belt graph: Backlog -> Active -> QA -> Shipped with bottleneck alerts',

  mount(root, bus, host) {
    let rafId = null;
    let beltPhase = 0;
    let zoom = 1.0;
    let panX = 0;
    let panY = 0;
    let dragInfo = null;
    let laneHitBoxes = [];

    root.innerHTML = `
      <div class="fac-root">
        <div class="fac-topbar">
          <div class="fac-metrics" id="fac-metrics"></div>
          <div class="fac-zoom-ctrls">
            <button type="button" class="fac-zbtn" id="fac-zoom-out" title="Zoom Out">-</button>
            <span class="fac-zlabel" id="fac-zoom-label">100%</span>
            <button type="button" class="fac-zbtn" id="fac-zoom-in" title="Zoom In">+</button>
            <button type="button" class="fac-zbtn" id="fac-zoom-fit" title="Reset View">Fit</button>
          </div>
        </div>

        <div class="fac-lane-strip" id="fac-lane-strip"></div>
        <div class="fac-pavilion-dock" id="fac-pavilion-dock"></div>

        <div class="fac-main">
          <div class="fac-canvas-col" id="fac-canvas-col">
            <canvas class="fac-canvas" id="fac-canvas"></canvas>
            <div class="fac-legend">
              <span><i class="fac-dot ok"></i>Flowing</span>
              <span><i class="fac-dot warn"></i>Bottleneck / Approval</span>
              <span><i class="fac-dot paused"></i>Paused Belt</span>
            </div>
          </div>
          <aside class="fac-inspector" id="fac-inspector"></aside>
        </div>
      </div>
    `;

    const metricsEl = root.querySelector('#fac-metrics');
    const laneStripEl = root.querySelector('#fac-lane-strip');
    const pavilionDockEl = root.querySelector('#fac-pavilion-dock');
    const canvasCol = root.querySelector('#fac-canvas-col');
    const canvas = root.querySelector('#fac-canvas');
    const inspectorEl = root.querySelector('#fac-inspector');
    const zoomLabelEl = root.querySelector('#fac-zoom-label');
    const ctx = canvas.getContext('2d');

    function selectedPillar() {
      return bus.getPillar(bus.state.selectedPillarId) || bus.state.pillars[0];
    }

    function resize() {
      const dpr = Math.min(window.devicePixelRatio || 1, 2);
      const r = canvasCol.getBoundingClientRect();
      if (r.width > 0 && r.height > 0) {
        canvas.width = Math.round(r.width * dpr);
        canvas.height = Math.round(r.height * dpr);
      }
    }

    function setZoom(next) {
      zoom = Math.max(0.75, Math.min(1.6, Math.round(next * 100) / 100));
      if (zoom === 1.0) {
        panX = 0;
        panY = 0;
      }
      zoomLabelEl.textContent = `${Math.round(zoom * 100)}%`;
    }

    function drawBeltSegment(x1, x2, y, laneHeight, status, speedMul, isDark) {
      const bh = Math.max(12, Math.min(18, laneHeight * 0.24));
      const top = y - bh / 2;
      const w = x2 - x1;
      if (w <= 4) return;

      // Belt track steel rails
      ctx.fillStyle = isDark ? '#1a2029' : '#d5d0c4';
      ctx.fillRect(x1, top - 2, w, bh + 4);
      ctx.strokeStyle = isDark ? '#3a4658' : '#8a8475';
      ctx.lineWidth = 1.2;
      ctx.strokeRect(x1, top - 2, w, bh + 4);

      // Inner moving belt bed
      const beltBed =
        status === 'paused'
          ? isDark
            ? '#331c20'
            : '#f8d7da'
          : status === 'bottleneck'
            ? isDark
              ? '#382a13'
              : '#fdecc8'
            : isDark
              ? '#242b35'
              : '#e6e1d5';
      ctx.fillStyle = beltBed;
      ctx.fillRect(x1 + 1, top, w - 2, bh);

      // Animated chevrons (Factorio yellow/red/blue express tint)
      const chevronColor =
        status === 'paused'
          ? '#f43f5e'
          : status === 'bottleneck'
            ? '#f59e0b'
            : speedMul > 1.2
              ? '#38bdf8'
              : '#eab308';

      ctx.save();
      ctx.beginPath();
      ctx.rect(x1 + 1, top, w - 2, bh);
      ctx.clip();

      const spacing = 16;
      const offset = status === 'paused' ? 0 : (beltPhase * 22 * speedMul) % spacing;
      ctx.strokeStyle = chevronColor;
      ctx.lineWidth = 1.8;
      ctx.globalAlpha = status === 'paused' ? 0.45 : 0.85;
      for (let x = x1 - spacing + offset; x < x2 + spacing; x += spacing) {
        ctx.beginPath();
        ctx.moveTo(x - 4, top + 3);
        ctx.lineTo(x + 2, y);
        ctx.lineTo(x - 4, top + bh - 3);
        ctx.stroke();
      }
      ctx.restore();
    }

    function drawBeltItems(x1, x2, y, count, color, status, laneIdx, pinnedSet, entities) {
      const w = x2 - x1;
      if (w < 24 || count <= 0) return;
      const shown = Math.min(4, Math.max(1, count));
      for (let i = 0; i < shown; i++) {
        const baseT = (i + 0.35) / shown;
        const t =
          status === 'paused'
            ? baseT
            : status === 'bottleneck'
              ? Math.min(0.86, baseT * 0.7 + ((beltPhase * 0.12) % 0.14))
              : (baseT + beltPhase * 0.16) % 1;
        const ix = x1 + 8 + t * (w - 16);
        const iy = y + (i % 2 === 0 ? -3.5 : 3.5);
        const ent = entities && entities[i % entities.length];
        const isPinned = ent && pinnedSet.has(ent.name);

        // Item plate / science pack token
        ctx.save();
        ctx.fillStyle = isPinned ? '#fde047' : color;
        ctx.strokeStyle = '#0b1017';
        ctx.lineWidth = 1.2;
        ctx.beginPath();
        ctx.roundRect(ix - 5.5, iy - 4.5, 11, 9, 2.5);
        ctx.fill();
        ctx.stroke();

        // Specular core dot
        ctx.fillStyle = '#ffffff';
        ctx.globalAlpha = 0.72;
        ctx.fillRect(ix - 2, iy - 2, 3, 2);
        ctx.restore();
      }
    }

    function drawFactory() {
      beltPhase += 0.022;
      const dpr = Math.min(window.devicePixelRatio || 1, 2);
      const W = canvas.width / dpr;
      const H = canvas.height / dpr;
      if (W <= 0 || H <= 0) return;

      const isDark = bus.state.theme === 'dark';
      const pillars = bus.state.pillars || [];
      const selId = selectedPillar()?.id;
      const pinnedSet = new Set(bus.state.controls?.pinned_tasks || []);

      ctx.save();
      ctx.scale(dpr, dpr);

      // Factory steel floor background
      ctx.fillStyle = isDark ? '#12161d' : '#f1ede4';
      ctx.fillRect(0, 0, W, H);

      // Blueprint grid
      ctx.strokeStyle = isDark ? 'rgba(148, 163, 184, 0.07)' : 'rgba(29, 28, 25, 0.07)';
      ctx.lineWidth = 1;
      const gStep = 28;
      for (let x = 0; x < W; x += gStep) {
        ctx.beginPath();
        ctx.moveTo(x, 0);
        ctx.lineTo(x, H);
        ctx.stroke();
      }
      for (let y = 0; y < H; y += gStep) {
        ctx.beginPath();
        ctx.moveTo(0, y);
        ctx.lineTo(W, y);
        ctx.stroke();
      }

      // Apply zoom & pan around center
      ctx.save();
      ctx.translate(W / 2 + panX, H / 2 + panY);
      ctx.scale(zoom, zoom);
      ctx.translate(-W / 2, -H / 2);

      const padX = W < 500 ? 10 : 24;
      const headerH = W < 500 ? 34 : 38;
      const bottomPad = W < 500 ? 8 : 34;
      const usableW = Math.max(320, W - padX * 2);
      const usableH = Math.max(200, H - headerH - bottomPad);
      const laneCount = Math.max(1, pillars.length);
      const laneH = usableH / laneCount;

      // 4 Stage X centers
      const colPositions = [
        padX + usableW * 0.11,
        padX + usableW * 0.38,
        padX + usableW * 0.66,
        padX + usableW * 0.89,
      ];

      // Draw Stage Column Headers
      for (let c = 0; c < STAGES.length; c++) {
        const cx = colPositions[c];
        const colW = usableW * 0.22;

        // Vertical column guide
        ctx.fillStyle = isDark ? 'rgba(255,255,255,0.018)' : 'rgba(29,28,25,0.025)';
        ctx.fillRect(cx - colW / 2, headerH, colW, usableH);

        // Header plate
        ctx.fillStyle = isDark ? '#1c2330' : '#e6e0d2';
        ctx.strokeStyle = isDark ? '#323e52' : '#c2b9a7';
        ctx.lineWidth = 1;
        ctx.beginPath();
        ctx.roundRect(cx - colW / 2 + 4, 6, colW - 8, 22, 5);
        ctx.fill();
        ctx.stroke();

        ctx.fillStyle = isDark ? '#f59e0b' : '#9a3412';
        ctx.font = `800 ${W < 500 ? 9 : 11}px ui-monospace, SFMono-Regular, Menlo, monospace`;
        ctx.textAlign = 'center';
        ctx.fillText(STAGES[c].label, cx, 20.5);
      }

      // Draw each Venture Pillar Lane + Assemblers + Animated Conveyor Belts
      laneHitBoxes = [];
      const compact = W < 540;

      pillars.forEach((p, idx) => {
        const laneTop = headerH + idx * laneH;
        const cy = compact ? laneTop + laneH * 0.5 : laneTop + laneH * 0.56;
        const isSel = p.id === selId;
        const status = p.paused ? 'paused' : p.bottleneck ? 'bottleneck' : 'flowing';
        const accent = isDark ? p.darkColor || p.color : p.color;
        const flash = status === 'bottleneck' || status === 'paused' ? 0.55 + 0.45 * Math.sin(beltPhase * 5.2 + idx) : 0;

        // Track hit box in screen coordinates (adjusted for zoom/pan)
        const toScreenX = (lx) => (lx - W / 2) * zoom + W / 2 + panX;
        const toScreenY = (ly) => (ly - H / 2) * zoom + H / 2 + panY;
        laneHitBoxes.push({
          id: p.id,
          x1: toScreenX(padX),
          y1: toScreenY(laneTop + 3),
          x2: toScreenX(padX + usableW),
          y2: toScreenY(laneTop + laneH - 3),
        });

        // Lane floor bay card
        ctx.save();
        ctx.fillStyle = isSel
          ? isDark
            ? 'rgba(245, 158, 11, 0.09)'
            : 'rgba(180, 83, 9, 0.08)'
          : isDark
            ? 'rgba(22, 28, 37, 0.72)'
            : 'rgba(255, 255, 255, 0.65)';
        ctx.strokeStyle = isSel
          ? '#f59e0b'
          : status === 'paused'
            ? `rgba(244, 63, 94, ${(0.35 + 0.45 * flash).toFixed(2)})`
            : status === 'bottleneck'
              ? `rgba(245, 158, 11, ${(0.32 + 0.45 * flash).toFixed(2)})`
              : isDark
                ? 'rgba(148, 163, 184, 0.14)'
                : 'rgba(29, 28, 25, 0.12)';
        ctx.lineWidth = isSel ? 2 : 1.1;
        ctx.beginPath();
        ctx.roundRect(padX, laneTop + 3, usableW, laneH - 6, 8);
        ctx.fill();
        ctx.stroke();
        ctx.restore();

        // Hazard corner stripe on bottleneck or paused lanes
        if (status !== 'flowing') {
          ctx.save();
          ctx.fillStyle = status === 'paused' ? `rgba(244, 63, 94, ${(0.45 + 0.45 * flash).toFixed(2)})` : `rgba(245, 158, 11, ${(0.45 + 0.45 * flash).toFixed(2)})`;
          ctx.fillRect(padX + 2, laneTop + 7, 4, laneH - 14);
          ctx.restore();
        }

        // Lane label top-left (desktop only; compact mobile uses pill strip directly above canvas)
        if (!compact) {
          ctx.fillStyle = isDark ? '#f1f5f9' : '#1c1917';
          ctx.font = '750 11.5px ui-sans-serif, system-ui, sans-serif';
          ctx.textAlign = 'left';
          ctx.fillText(`${p.shortName} (${p.progressPct}%)`, padX + 12, laneTop + 20);

          ctx.fillStyle = isDark ? '#94a3b8' : '#57534e';
          ctx.font = '600 9.5px ui-monospace, SFMono-Regular, Menlo, monospace';
          ctx.textAlign = 'right';
          const statusTag = status === 'paused' ? 'PAUSED' : status === 'bottleneck' ? 'BOTTLENECK' : 'FLOWING';
          ctx.fillText(`${p.branch}@${p.sha} | ${statusTag}`, padX + usableW - 12, laneTop + 20);
        }

        const speedMul = p.progressPct >= 90 ? 1.45 : p.progressPct >= 85 ? 1.15 : 0.9;

        // Draw 3 Conveyor Belts connecting the 4 stages
        const nodeHalfW = compact ? 26 : 44;
        const asmHalfW = compact ? 38 : 66;

        // Belt 1: Backlog -> Active Assembler
        drawBeltSegment(colPositions[0] + nodeHalfW, colPositions[1] - asmHalfW, cy, laneH, status, speedMul, isDark);
        drawBeltItems(colPositions[0] + nodeHalfW, colPositions[1] - asmHalfW, cy, (p.stages?.backlog || 1) + 1, accent, status, idx, pinnedSet, p.entities);

        // Belt 2: Active Assembler -> QA Approval
        drawBeltSegment(colPositions[1] + asmHalfW, colPositions[2] - nodeHalfW, cy, laneH, status, speedMul, isDark);
        drawBeltItems(colPositions[1] + asmHalfW, colPositions[2] - nodeHalfW, cy, (p.stages?.active || 2), accent, status, idx, pinnedSet, p.entities);

        // Belt 3: QA Approval -> Shipped Silo
        drawBeltSegment(colPositions[2] + nodeHalfW, colPositions[3] - nodeHalfW, cy, laneH, status === 'paused' ? 'paused' : 'flowing', speedMul, isDark);
        drawBeltItems(colPositions[2] + nodeHalfW, colPositions[3] - nodeHalfW, cy, (p.stages?.shipped || 2), '#10b981', status === 'paused' ? 'paused' : 'flowing', idx, pinnedSet, p.entities);

        // Stage 1: Backlog Buffer Chest
        const bW = nodeHalfW * 2;
        const bH = Math.min(36, laneH * 0.44);
        ctx.fillStyle = isDark ? '#1e2736' : '#e7e2d7';
        ctx.strokeStyle = isDark ? '#475569' : '#8a8275';
        ctx.lineWidth = 1.4;
        ctx.beginPath();
        ctx.roundRect(colPositions[0] - nodeHalfW, cy - bH / 2, bW, bH, 6);
        ctx.fill();
        ctx.stroke();
        ctx.fillStyle = isDark ? '#cbd5e1' : '#292524';
        ctx.font = `700 ${compact ? 10 : 11}px ui-monospace, monospace`;
        ctx.textAlign = 'center';
        ctx.fillText(`IN:${p.stages?.backlog ?? 1}`, colPositions[0], cy + 4);

        // Stage 2: Main Assembler / Foundry Machine
        const aW = asmHalfW * 2;
        const aH = Math.min(48, laneH * 0.56);
        ctx.fillStyle = isDark ? '#192230' : '#ffffff';
        ctx.strokeStyle = isSel ? '#f59e0b' : accent;
        ctx.lineWidth = isSel ? 2.2 : 1.7;
        ctx.beginPath();
        ctx.roundRect(colPositions[1] - asmHalfW, cy - aH / 2, aW, aH, 8);
        ctx.fill();
        ctx.stroke();

        // Spinning gear inside assembler
        const gearSpeed = status === 'paused' ? 0 : status === 'bottleneck' ? 0.45 : 1.5;
        drawGear(
          ctx,
          colPositions[1] - asmHalfW + (compact ? 16 : 22),
          cy,
          compact ? 10 : 13,
          compact ? 7 : 9,
          6,
          beltPhase * gearSpeed + idx,
          accent,
          isDark ? '#0f172a' : '#44403c'
        );

        // Assembler telemetry readout
        ctx.textAlign = 'left';
        ctx.fillStyle = isDark ? '#f8fafc' : '#1c1917';
        ctx.font = `800 ${compact ? 9.5 : 11}px ui-monospace, monospace`;
        const tx = colPositions[1] - asmHalfW + (compact ? 30 : 40);
        ctx.fillText(`${p.progressPct}%`, tx, cy - 2);

        // Progress bar inside assembler
        const barW = aW - (compact ? 36 : 50);
        ctx.fillStyle = isDark ? '#0f172a' : '#e5e0d4';
        ctx.fillRect(tx, cy + 4, barW, 5);
        ctx.fillStyle = status === 'paused' ? '#f43f5e' : status === 'bottleneck' ? '#f59e0b' : '#10b981';
        ctx.fillRect(tx, cy + 4, Math.round((barW * p.progressPct) / 100), 5);

        // Status beacon LED top-right of assembler
        ctx.beginPath();
        ctx.arc(colPositions[1] + asmHalfW - 8, cy - aH / 2 + 8, 4, 0, Math.PI * 2);
        ctx.fillStyle = status === 'paused' ? '#f43f5e' : status === 'bottleneck' ? '#f59e0b' : '#22c55e';
        ctx.fill();

        // Stage 3: QA / Owner Approval Inserter
        ctx.fillStyle =
          status === 'bottleneck'
            ? isDark
              ? `rgba(180, 83, 9, ${(0.45 + 0.35 * flash).toFixed(2)})`
              : '#fef3c7'
            : isDark
              ? '#1e2736'
              : '#e7e2d7';
        ctx.strokeStyle = status === 'bottleneck' ? '#f59e0b' : isDark ? '#475569' : '#8a8275';
        ctx.lineWidth = status === 'bottleneck' ? 2 : 1.4;
        ctx.beginPath();
        ctx.roundRect(colPositions[2] - nodeHalfW, cy - bH / 2, bW, bH, 6);
        ctx.fill();
        ctx.stroke();
        ctx.fillStyle = status === 'bottleneck' ? (isDark ? '#fde68a' : '#92400e') : isDark ? '#cbd5e1' : '#292524';
        ctx.font = `800 ${compact ? 9.5 : 10.5}px ui-monospace, monospace`;
        ctx.textAlign = 'center';
        ctx.fillText(status === 'bottleneck' ? `HOLD:${p.stages?.qa ?? 1}` : `QA:${p.stages?.qa ?? 1}`, colPositions[2], cy + 4);

        // Stage 4: Shipped Output Silo
        ctx.fillStyle = isDark ? '#122620' : '#dcfce7';
        ctx.strokeStyle = '#10b981';
        ctx.lineWidth = 1.5;
        ctx.beginPath();
        ctx.roundRect(colPositions[3] - nodeHalfW, cy - bH / 2, bW, bH, 6);
        ctx.fill();
        ctx.stroke();
        ctx.fillStyle = isDark ? '#6ee7b7' : '#166534';
        ctx.font = `800 ${compact ? 9.5 : 10.5}px ui-monospace, monospace`;
        ctx.textAlign = 'center';
        ctx.fillText(`OUT:${p.stages?.shipped ?? 2}`, colPositions[3], cy + 4);
      });

      ctx.restore();
      ctx.restore();
    }

    function renderMetricsAndStrip() {
      const st = bus.state;
      const pillars = st.pillars || [];
      const bottlenecks = pillars.filter((p) => p.bottleneck || p.paused).length;
      const running = pillars.filter((p) => !p.paused).length;
      const totalItems = pillars.reduce(
        (acc, p) => acc + (p.stages?.backlog || 0) + (p.stages?.active || 0) + (p.stages?.qa || 0) + (p.stages?.shipped || 0),
        0
      );
      const hermes = (st.observers || []).find((o) => o.name === 'hermes');
      const host = st.host || {};
      const rooms = st.willowRooms || [];
      const branchedRooms = rooms.filter((rm) => Array.isArray(rm.heads) && rm.heads.length > 1).length;

      metricsEl.innerHTML = `
        <span class="fac-chip"><strong>BELT ITEMS</strong> ${totalItems}</span>
        <span class="fac-chip"><strong>ASSEMBLERS</strong> ${running}/${pillars.length}</span>
        <span class="fac-chip ${bottlenecks > 0 ? 'warn' : 'ok'}"><strong>BOTTLENECKS</strong> ${bottlenecks}</span>
        ${
          rooms.length > 0
            ? `<span class="fac-chip ${branchedRooms > 0 ? 'warn' : 'ok'}"><strong>PAVILIONS</strong> ${rooms.length}${branchedRooms > 0 ? ` (${branchedRooms} branched)` : ''}</span>`
            : ''
        }
        <span class="fac-chip hide-sm"><strong>${st.transportMode === 'live' ? 'HOST' : 'REPOS'}</strong> ${
          st.transportMode === 'live'
            ? `ld ${Number(host.load_1 || 0).toFixed(2)} | RAM ${host.mem_used_pct || 0}%`
            : `${st.pulseMeta?.summary?.repos_touched_today || 19} today`
        }</span>
        <span class="fac-chip hide-sm"><strong>HERMES</strong> ${escapeHtml(hermes ? hermes.status : 'standby')}</span>
      `;

      const selId = selectedPillar()?.id;
      laneStripEl.innerHTML = pillars
        .map((p) => {
          const stCls = p.paused ? 'paused' : p.bottleneck ? 'warn' : 'ok';
          return `
            <button type="button" class="fac-lane-pill ${p.id === selId ? 'active' : ''}" data-lane="${p.id}">
              <span class="fac-dot ${stCls}"></span>
              <span>${escapeHtml(p.shortName)}</span>
              <span class="fac-pill-pct">${p.progressPct}%</span>
            </button>`;
        })
        .join('');

      for (const btn of laneStripEl.querySelectorAll('[data-lane]')) {
        btn.addEventListener('click', () => bus.selectPillar(btn.dataset.lane));
      }
    }

    function renderInspector() {
      const st = bus.state;
      const p = selectedPillar();
      if (!p) return;
      const pinned = new Set(st.controls?.pinned_tasks || []);
      const statusLabel = p.paused ? 'PAUSED' : p.bottleneck ? 'BOTTLENECK' : 'FLOWING';
      const statusClass = p.paused ? 'danger' : p.bottleneck ? 'warn' : 'ok';

      const entitiesHtml = (p.entities || []).length
        ? p.entities
            .slice(0, 8)
            .map((e) => {
              const isPinned = pinned.has(e.name);
              return `
                <div class="fac-ent-row">
                  <div style="min-width:0">
                    <div class="fac-ent-name">
                      <span class="status-dot ${String(e.status).includes('blocked') ? 'blocked' : 'working'}"></span>
                      <span>${escapeHtml(e.name.split('(')[0].trim())}</span>
                      <span class="pill-badge">${e.progressPct}%</span>
                    </div>
                    <div class="fac-ent-sub">${escapeHtml(e.ownerCall || e.latestShipped || e.role)}</div>
                  </div>
                  <button type="button" class="btn fac-pin-btn ${isPinned ? 'btn-primary' : ''}" data-pin="${escapeHtml(e.name)}">${isPinned ? 'Pinned' : 'Pin'}</button>
                </div>`;
            })
            .join('')
        : `<div style="font-size:.8rem;color:var(--fg-muted)">No entities mapped to this lane yet.</div>`;

      const commitsHtml = (st.recentCommits || [])
        .slice(0, 4)
        .map(
          (c) => `
            <div class="fac-commit-row">
              <code>${escapeHtml(c.repo)}@${escapeHtml(c.sha)}</code>
              <span>${escapeHtml(c.subject || c.branch)}</span>
            </div>`
        )
        .join('');

      inspectorEl.innerHTML = `
        <section class="fac-card">
          <div class="fac-card-head">
            <div>
              <div class="fac-card-title">${escapeHtml(p.name)}</div>
              <div class="fac-card-sub"><code>${escapeHtml(p.branch)}@${escapeHtml(p.sha)}</code> | Avg ${p.progressPct}%</div>
            </div>
            <span class="fac-status-badge ${statusClass}">${statusLabel}</span>
          </div>
          <p class="fac-northstar">${escapeHtml(p.northStar)}</p>
          <div class="fac-stage-kpis">
            <div><small>Backlog</small><strong>${p.stages?.backlog ?? 0}</strong></div>
            <div><small>Active</small><strong>${p.stages?.active ?? 0}</strong></div>
            <div><small>QA/Approval</small><strong>${p.stages?.qa ?? 0}</strong></div>
            <div><small>Shipped</small><strong>${p.stages?.shipped ?? 0}</strong></div>
          </div>
          <div class="fac-actions-row">
            <button type="button" class="btn ${p.paused ? 'btn-ok' : 'btn-warn'}" id="fac-toggle-lane">
              ${p.paused ? 'Resume Belt Lane' : 'Pause Belt Lane'}
            </button>
            <button type="button" class="btn" id="fac-pin-pillar">
              ${pinned.has(p.shortName) ? 'Unpin Lane' : 'Pin Lane'}
            </button>
          </div>
        </section>

        <section class="fac-card">
          <div class="fac-section-label">Lane Entities &amp; Progress (${(p.entities || []).length})</div>
          <div class="fac-ent-list">${entitiesHtml}</div>
        </section>

        <section class="fac-card">
          <div class="fac-section-label">Steward Operator Note</div>
          <form id="fac-note-form" style="display:flex;gap:6px">
            <input type="text" id="fac-note-input" placeholder="Log note for ${escapeHtml(p.shortName)}..." style="flex:1;min-width:0;padding:7px 9px;border-radius:8px;border:1px solid var(--border-strong);background:var(--bg-elev);outline:none" autocomplete="off">
            <button type="submit" class="btn btn-primary">Log</button>
          </form>
        </section>

        <section class="fac-card">
          <div class="fac-section-label">Recent Commits on Floor</div>
          <div class="fac-commits">${commitsHtml}</div>
        </section>
      `;

      inspectorEl.querySelector('#fac-toggle-lane').addEventListener('click', () => {
        if (p.paused) bus.resumeLane(p.id);
        else bus.pauseLane(p.id);
      });

      inspectorEl.querySelector('#fac-pin-pillar').addEventListener('click', () => {
        bus.pinTask(p.shortName);
      });

      for (const b of inspectorEl.querySelectorAll('[data-pin]')) {
        b.addEventListener('click', () => bus.pinTask(b.dataset.pin));
      }

      const noteForm = inspectorEl.querySelector('#fac-note-form');
      const noteInp = inspectorEl.querySelector('#fac-note-input');
      noteForm.addEventListener('submit', (e) => {
        e.preventDefault();
        const txt = noteInp.value.trim();
        if (!txt) return;
        noteInp.value = '';
        bus.noteSteward(`[${p.shortName}] ${txt}`);
      });
    }

    // Zoom & pan controls
    root.querySelector('#fac-zoom-in').addEventListener('click', () => setZoom(zoom + 0.15));
    root.querySelector('#fac-zoom-out').addEventListener('click', () => setZoom(zoom - 0.15));
    root.querySelector('#fac-zoom-fit').addEventListener('click', () => setZoom(1.0));

    canvas.addEventListener('pointerdown', (e) => {
      const r = canvas.getBoundingClientRect();
      dragInfo = {
        startX: e.clientX - r.left,
        startY: e.clientY - r.top,
        origPanX: panX,
        origPanY: panY,
        moved: false,
      };
    });

    canvas.addEventListener('pointermove', (e) => {
      if (!dragInfo) return;
      const r = canvas.getBoundingClientRect();
      const dx = e.clientX - r.left - dragInfo.startX;
      const dy = e.clientY - r.top - dragInfo.startY;
      if (Math.hypot(dx, dy) > 6 && zoom > 1.0) {
        dragInfo.moved = true;
        panX = dragInfo.origPanX + dx;
        panY = dragInfo.origPanY + dy;
      }
    });

    canvas.addEventListener('pointerup', (e) => {
      if (!dragInfo) return;
      const wasMoved = dragInfo.moved;
      dragInfo = null;
      if (wasMoved) return;

      const r = canvas.getBoundingClientRect();
      const x = e.clientX - r.left;
      const y = e.clientY - r.top;
      for (const box of laneHitBoxes) {
        if (x >= box.x1 && x <= box.x2 && y >= box.y1 && y <= box.y2) {
          bus.selectPillar(box.id);
          return;
        }
      }
    });

    const onResize = () => resize();
    window.addEventListener('resize', onResize);

    resize();
    renderMetricsAndStrip();
    renderWillowPavilionStrip(pavilionDockEl, bus, {
      compact: true,
      skin: 'factorio',
      onOpenConsole: () => host?.activate('rooms'),
    });
    renderInspector();

    const loop = () => {
      drawFactory();
      rafId = requestAnimationFrame(loop);
    };
    rafId = requestAnimationFrame(loop);

    const unsub = bus.subscribe((_state, kind) => {
      if (kind !== 'tick') {
        renderMetricsAndStrip();
        renderWillowPavilionStrip(pavilionDockEl, bus, {
          compact: true,
          skin: 'factorio',
          onOpenConsole: () => host?.activate('rooms'),
        });
        renderInspector();
      }
    });

    return () => {
      cancelAnimationFrame(rafId);
      window.removeEventListener('resize', onResize);
      unsub();
    };
  },
};
