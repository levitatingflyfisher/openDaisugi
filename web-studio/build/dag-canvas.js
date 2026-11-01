/**
 * dag-canvas.js
 * Interactive pan/zoom/drag Action-DAG Canvas using synchronized SVG edges + accessible HTML node cards.
 * Supports mouse & touch drag, port-to-port edge wiring with live preview curve, edge deletion,
 * zoom-to-fit, and topological wave highlight animation. Zero external dependencies.
 */

import { TIERS } from './dag-engine.js';

const NODE_WIDTH = 248;
const NODE_HEIGHT = 132;
const PORT_Y_OFFSET = 64;

export class DagCanvas {
  constructor(containerEl, callbacks) {
    this.container = containerEl;
    this.cb = callbacks;

    this.dag = null;
    this.selectedNodeId = null;
    this.activeWaveIds = new Set();

    // Camera state
    this.tx = 24;
    this.ty = 24;
    this.scale = 1;

    // Interaction state
    this.draggingNode = null;
    this.panning = null;
    this.wiringFromId = null;
    this.wirePointerWorld = null;

    this._buildDom();
    this._bindEvents();
  }

  _buildDom() {
    this.container.innerHTML = '';

    this.viewport = document.createElement('div');
    this.viewport.className = 'dag-viewport';
    this.viewport.setAttribute('role', 'region');
    this.viewport.setAttribute('aria-label', 'Interactive Action-DAG Canvas');

    this.world = document.createElement('div');
    this.world.className = 'dag-world';

    const svgNS = 'http://www.w3.org/2000/svg';
    this.svg = document.createElementNS(svgNS, 'svg');
    this.svg.setAttribute('class', 'dag-edges-svg');
    this.svg.setAttribute('width', '4000');
    this.svg.setAttribute('height', '2600');
    this.svg.setAttribute('viewBox', '0 0 4000 2600');

    const defs = document.createElementNS(svgNS, 'defs');
    defs.innerHTML = `
      <marker id="dag-arrow" viewBox="0 0 10 10" refX="8.5" refY="5" markerWidth="6.5" markerHeight="6.5" orient="auto-start-reverse">
        <path d="M 0 1.5 L 9 5 L 0 8.5 z" class="dag-arrow-fill"></path>
      </marker>
      <marker id="dag-arrow-active" viewBox="0 0 10 10" refX="8.5" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse">
        <path d="M 0 1.5 L 9 5 L 0 8.5 z" class="dag-arrow-active-fill"></path>
      </marker>
    `;
    this.svg.appendChild(defs);

    this.edgeGroup = document.createElementNS(svgNS, 'g');
    this.svg.appendChild(this.edgeGroup);

    this.previewPath = document.createElementNS(svgNS, 'path');
    this.previewPath.setAttribute('class', 'dag-wire-preview');
    this.previewPath.setAttribute('marker-end', 'url(#dag-arrow-active)');
    this.svg.appendChild(this.previewPath);

    this.nodesLayer = document.createElement('div');
    this.nodesLayer.className = 'dag-nodes-layer';

    this.emptyState = document.createElement('div');
    this.emptyState.className = 'dag-empty-overlay';
    this.emptyState.innerHTML = `
      <div class="dag-empty-card">
        <strong>Empty Action-DAG</strong>
        <p>Click any tier button above (Frontier LLM, CPU-ARC Script, Plain Script, Human Gate) to place your first node, then wire output ports to input ports.</p>
      </div>
    `;

    this.world.appendChild(this.svg);
    this.world.appendChild(this.nodesLayer);
    this.viewport.appendChild(this.world);
    this.viewport.appendChild(this.emptyState);
    this.container.appendChild(this.viewport);
  }

  _bindEvents() {
    this.viewport.addEventListener('pointerdown', (e) => {
      // Only pan when clicking empty canvas background or SVG background
      if (e.target.closest('.dag-node') || e.target.closest('.dag-edge-hit')) return;
      if (this.wiringFromId) {
        this.cancelWiring();
        return;
      }
      this.panning = {
        pointerId: e.pointerId,
        startX: e.clientX,
        startY: e.clientY,
        origTx: this.tx,
        origTy: this.ty,
      };
      this.viewport.classList.add('is-panning');
      this.viewport.setPointerCapture(e.pointerId);
    });

    this.viewport.addEventListener('pointermove', (e) => {
      if (this.panning && e.pointerId === this.panning.pointerId) {
        this.tx = this.panning.origTx + (e.clientX - this.panning.startX);
        this.ty = this.panning.origTy + (e.clientY - this.panning.startY);
        this._applyTransform();
        return;
      }

      if (this.draggingNode && e.pointerId === this.draggingNode.pointerId) {
        const dx = (e.clientX - this.draggingNode.startX) / this.scale;
        const dy = (e.clientY - this.draggingNode.startY) / this.scale;
        const nx = Math.max(16, Math.round(this.draggingNode.origX + dx));
        const ny = Math.max(16, Math.round(this.draggingNode.origY + dy));
        this.draggingNode.moved = this.draggingNode.moved || Math.abs(dx) > 3 || Math.abs(dy) > 3;
        this.draggingNode.lastX = nx;
        this.draggingNode.lastY = ny;
        this.draggingNode.el.style.transform = `translate(${nx}px, ${ny}px)`;
        const step = this.dag?.steps.find((s) => s.id === this.draggingNode.nodeId);
        if (step) {
          step.x = nx;
          step.y = ny;
          this._renderEdges();
        }
        return;
      }

      if (this.wiringFromId) {
        this.wirePointerWorld = this._clientToWorld(e.clientX, e.clientY);
        this._renderWirePreview();
      }
    });

    const endPointer = (e) => {
      if (this.panning && e.pointerId === this.panning.pointerId) {
        this.viewport.classList.remove('is-panning');
        try {
          this.viewport.releasePointerCapture(e.pointerId);
        } catch {
          // ignore
        }
        this.panning = null;
      }
      if (this.draggingNode && e.pointerId === this.draggingNode.pointerId) {
        const d = this.draggingNode;
        this.draggingNode = null;
        d.el.classList.remove('is-dragging');
        if (d.moved && this.cb.onNodeMove) {
          this.cb.onNodeMove(d.nodeId, d.lastX, d.lastY);
        }
      }
    };

    this.viewport.addEventListener('pointerup', endPointer);
    this.viewport.addEventListener('pointercancel', endPointer);

    this.viewport.addEventListener(
      'wheel',
      (e) => {
        e.preventDefault();
        const factor = e.deltaY < 0 ? 1.1 : 0.91;
        this.zoomAt(factor, e.clientX, e.clientY);
      },
      { passive: false }
    );
  }

  _clientToWorld(clientX, clientY) {
    const rect = this.viewport.getBoundingClientRect();
    return {
      x: (clientX - rect.left - this.tx) / this.scale,
      y: (clientY - rect.top - this.ty) / this.scale,
    };
  }

  _applyTransform() {
    this.world.style.transform = `translate(${this.tx}px, ${this.ty}px) scale(${this.scale})`;
    if (this.cb.onZoomChange) {
      this.cb.onZoomChange(Math.round(this.scale * 100));
    }
  }

  zoomAt(factor, clientX, clientY) {
    const rect = this.viewport.getBoundingClientRect();
    const cx = clientX !== undefined ? clientX - rect.left : rect.width / 2;
    const cy = clientY !== undefined ? clientY - rect.top : rect.height / 2;
    const nextScale = Math.min(1.85, Math.max(0.35, this.scale * factor));
    const ratio = nextScale / this.scale;
    this.tx = cx - (cx - this.tx) * ratio;
    this.ty = cy - (cy - this.ty) * ratio;
    this.scale = nextScale;
    this._applyTransform();
  }

  zoomIn() {
    this.zoomAt(1.18);
  }

  zoomOut() {
    this.zoomAt(0.84);
  }

  fitView() {
    if (!this.dag || this.dag.steps.length === 0) {
      this.tx = 24;
      this.ty = 24;
      this.scale = 1;
      this._applyTransform();
      return;
    }
    const rect = this.viewport.getBoundingClientRect();
    if (rect.width === 0 || rect.height === 0) return;

    let minX = Infinity;
    let minY = Infinity;
    let maxX = -Infinity;
    let maxY = -Infinity;
    for (const s of this.dag.steps) {
      const x = s.x || 0;
      const y = s.y || 0;
      minX = Math.min(minX, x);
      minY = Math.min(minY, y);
      maxX = Math.max(maxX, x + NODE_WIDTH);
      maxY = Math.max(maxY, y + NODE_HEIGHT);
    }

    const pad = 48;
    const contentW = Math.max(240, maxX - minX + pad * 2);
    const contentH = Math.max(180, maxY - minY + pad * 2);
    const nextScale = Math.min(1.1, Math.max(0.42, Math.min(rect.width / contentW, rect.height / contentH)));
    this.scale = nextScale;
    this.tx = Math.round((rect.width - (maxX - minX) * nextScale) / 2 - minX * nextScale);
    this.ty = Math.round((rect.height - (maxY - minY) * nextScale) / 2 - minY * nextScale);
    this._applyTransform();
  }

  cancelWiring() {
    this.wiringFromId = null;
    this.wirePointerWorld = null;
    this.previewPath.setAttribute('d', '');
    this.viewport.classList.remove('is-wiring');
    for (const el of this.nodesLayer.querySelectorAll('.is-wire-source')) {
      el.classList.remove('is-wire-source');
    }
    if (this.cb.onWiringChange) this.cb.onWiringChange(null);
  }

  setActiveWave(nodeIds = []) {
    this.activeWaveIds = new Set(nodeIds);
    for (const card of this.nodesLayer.querySelectorAll('.dag-node')) {
      card.classList.toggle('is-wave-active', this.activeWaveIds.has(card.dataset.nodeId));
    }
    this._renderEdges();
  }

  render(dag, selectedNodeId) {
    this.dag = dag;
    this.selectedNodeId = selectedNodeId;

    this.emptyState.hidden = dag.steps.length > 0;
    this._renderNodes();
    this._renderEdges();
    this._applyTransform();
  }

  _renderNodes() {
    this.nodesLayer.innerHTML = '';
    for (const step of this.dag.steps) {
      const tier = TIERS[step.tier] || TIERS.frontier_llm;
      const card = document.createElement('article');
      card.className = `dag-node tier-${step.tier}`;
      if (step.id === this.selectedNodeId) card.classList.add('is-selected');
      if (step.id === this.wiringFromId) card.classList.add('is-wire-source');
      if (this.activeWaveIds.has(step.id)) card.classList.add('is-wave-active');
      card.dataset.nodeId = step.id;
      card.style.transform = `translate(${step.x || 60}px, ${step.y || 80}px)`;

      const sc = step.shadow_checks || { passed: 0, total: 0, misses: 0 };
      const hasShadow = sc.total > 0;
      const pct = hasShadow ? Math.round((sc.passed / sc.total) * 100) : null;
      const shadowLabel = hasShadow
        ? `Shadow ${sc.passed}/${sc.total} (${pct}%)`
        : step.tier === 'human_gate'
          ? 'Human approval gate'
          : 'Baseline (uncompiled)';

      const z3Summary = this._z3BadgeText(step.envelope_scope);
      const latencyText = step.latency_ms >= 1000
        ? `${(step.latency_ms / 1000).toFixed(1)}s`
        : `${step.latency_ms}ms`;
      const costText = step.cost_usd === 0 ? '$0' : `$${step.cost_usd.toFixed(3)}`;

      card.innerHTML = `
        <button type="button" class="dag-port dag-port-in" data-port="in" title="Connect edge into ${this._esc(step.id)}" aria-label="Input port for ${this._esc(step.label)}"></button>
        <div class="dag-node-top">
          <span class="tier-pill tier-pill-${step.tier}">${this._esc(tier.label)}</span>
          <span class="z3-pill" title="Z3 envelope bound">Z3: ${this._esc(z3Summary)}</span>
        </div>
        <div class="dag-node-title">${this._esc(step.label)}</div>
        <div class="dag-node-meta">
          <span class="mono-id">${this._esc(step.id)}</span>
          <span>${latencyText} · ${costText}</span>
        </div>
        <div class="shadow-bar-wrap" title="${this._esc(shadowLabel)}">
          <div class="shadow-bar-track">
            <div class="shadow-bar-fill ${hasShadow && sc.misses > 0 ? 'has-miss' : ''}" style="width:${hasShadow ? pct : 0}%"></div>
          </div>
          <span class="shadow-bar-label">${this._esc(shadowLabel)}</span>
        </div>
        <button type="button" class="dag-port dag-port-out" data-port="out" title="Wire edge from ${this._esc(step.id)}" aria-label="Output port for ${this._esc(step.label)}"></button>
      `;

      // Port wiring interactions
      const outPort = card.querySelector('.dag-port-out');
      const inPort = card.querySelector('.dag-port-in');

      outPort.addEventListener('click', (e) => {
        e.stopPropagation();
        if (this.wiringFromId === step.id) {
          this.cancelWiring();
          return;
        }
        this.wiringFromId = step.id;
        this.wirePointerWorld = { x: (step.x || 0) + NODE_WIDTH + 30, y: (step.y || 0) + PORT_Y_OFFSET };
        this.viewport.classList.add('is-wiring');
        for (const el of this.nodesLayer.querySelectorAll('.is-wire-source')) {
          el.classList.remove('is-wire-source');
        }
        card.classList.add('is-wire-source');
        this._renderWirePreview();
        if (this.cb.onWiringChange) this.cb.onWiringChange(step.id);
      });

      inPort.addEventListener('click', (e) => {
        e.stopPropagation();
        if (!this.wiringFromId) return;
        const fromId = this.wiringFromId;
        this.cancelWiring();
        if (this.cb.onConnectEdge) {
          this.cb.onConnectEdge(fromId, step.id);
        }
      });

      // Drag & select node
      card.addEventListener('pointerdown', (e) => {
        if (e.target.closest('.dag-port')) return;
        e.stopPropagation();
        if (this.wiringFromId && this.wiringFromId !== step.id) {
          const fromId = this.wiringFromId;
          this.cancelWiring();
          if (this.cb.onConnectEdge) this.cb.onConnectEdge(fromId, step.id);
          return;
        }
        if (this.cb.onSelectNode) this.cb.onSelectNode(step.id);
        this.draggingNode = {
          pointerId: e.pointerId,
          nodeId: step.id,
          el: card,
          startX: e.clientX,
          startY: e.clientY,
          origX: step.x || 60,
          origY: step.y || 80,
          lastX: step.x || 60,
          lastY: step.y || 80,
          moved: false,
        };
        card.classList.add('is-dragging');
        this.viewport.setPointerCapture(e.pointerId);
      });

      this.nodesLayer.appendChild(card);
    }
  }

  _bezier(x1, y1, x2, y2) {
    const dx = Math.max(48, Math.abs(x2 - x1) * 0.45);
    return `M ${x1} ${y1} C ${x1 + dx} ${y1}, ${x2 - dx} ${y2}, ${x2} ${y2}`;
  }

  _renderEdges() {
    this.edgeGroup.innerHTML = '';
    if (!this.dag) return;
    const svgNS = 'http://www.w3.org/2000/svg';
    const byId = new Map(this.dag.steps.map((s) => [s.id, s]));

    for (const target of this.dag.steps) {
      for (const depId of target.depends_on || []) {
        const src = byId.get(depId);
        if (!src) continue;
        const x1 = (src.x || 0) + NODE_WIDTH;
        const y1 = (src.y || 0) + PORT_Y_OFFSET;
        const x2 = target.x || 0;
        const y2 = (target.y || 0) + PORT_Y_OFFSET;
        const d = this._bezier(x1, y1, x2, y2);

        const isActive =
          this.activeWaveIds.has(depId) ||
          this.activeWaveIds.has(target.id) ||
          depId === this.selectedNodeId ||
          target.id === this.selectedNodeId;

        const g = document.createElementNS(svgNS, 'g');
        g.setAttribute('class', isActive ? 'dag-edge-group is-active' : 'dag-edge-group');

        const visible = document.createElementNS(svgNS, 'path');
        visible.setAttribute('d', d);
        visible.setAttribute('class', 'dag-edge-path');
        visible.setAttribute('marker-end', isActive ? 'url(#dag-arrow-active)' : 'url(#dag-arrow)');

        const hit = document.createElementNS(svgNS, 'path');
        hit.setAttribute('d', d);
        hit.setAttribute('class', 'dag-edge-hit');
        const title = document.createElementNS(svgNS, 'title');
        title.textContent = `Edge ${depId} -> ${target.id} (click to delete)`;
        hit.appendChild(title);

        hit.addEventListener('click', (e) => {
          e.stopPropagation();
          if (this.cb.onDeleteEdge) this.cb.onDeleteEdge(depId, target.id);
        });

        g.appendChild(visible);
        g.appendChild(hit);
        this.edgeGroup.appendChild(g);
      }
    }
  }

  _renderWirePreview() {
    if (!this.wiringFromId || !this.wirePointerWorld || !this.dag) {
      this.previewPath.setAttribute('d', '');
      return;
    }
    const src = this.dag.steps.find((s) => s.id === this.wiringFromId);
    if (!src) return;
    const x1 = (src.x || 0) + NODE_WIDTH;
    const y1 = (src.y || 0) + PORT_Y_OFFSET;
    const x2 = this.wirePointerWorld.x;
    const y2 = this.wirePointerWorld.y;
    this.previewPath.setAttribute('d', this._bezier(x1, y1, x2, y2));
  }

  _z3BadgeText(scope) {
    if (!scope) return 'unbounded';
    const net = scope.network ? 'net:on' : 'net:off';
    const writes = (scope.file_write || []).length;
    return writes > 0 ? `rw:${writes} · ${net}` : `ro · ${net}`;
  }

  _esc(str) {
    return String(str ?? '')
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;');
  }
}
