// Shared copy-paste, drag-drop, and file-picker media tray for Coppice Web
// and Canopy composers. Downscales large screenshots to <= 1568px on canvas
// (stripping client-side EXIF/GPS), uploads via POST /api/media, and renders
// removable thumbnail chips from same-origin /api/media/<sha256>?thumb=1 so
// Coppice's strict img-src 'self' CSP stays completely untouched.

import { escapeHtml } from './bus.js';

export const MAX_IMAGE_EDGE = 1568;
export const MAX_MEDIA_TRAY_ITEMS = 8;

const MEDIA_HANDLE_RE = /^media:\/\/sha256:([0-9a-f]{64})$/;
const ALLOWED_MIME_RE = /^(image\/(png|jpeg|webp|gif)|application\/pdf|audio\/(wav|mpeg|webm)|video\/(mp4|webm))$/i;
const RASTER_RESIZE_RE = /^image\/(png|jpeg|webp)$/i;

export function parseMediaHandle(raw) {
  const m = MEDIA_HANDLE_RE.exec(String(raw || '').trim());
  return m ? m[1] : '';
}

export function mediaHandleToThumbUrl(raw) {
  const sha = parseMediaHandle(raw);
  return sha ? `/api/media/${sha}?thumb=1` : '';
}

export function mediaHandleToFullUrl(raw) {
  const sha = parseMediaHandle(raw);
  return sha ? `/api/media/${sha}` : '';
}

export function extractEventAttachments(payload) {
  const raw = payload && Array.isArray(payload.attachments) ? payload.attachments : [];
  const out = [];
  const seen = new Set();
  for (const item of raw) {
    const h = String(item || '').trim();
    if (!parseMediaHandle(h) || seen.has(h)) continue;
    seen.add(h);
    out.push(h);
  }
  return out;
}

export function renderAttachmentStripHtml(attachments) {
  const list = Array.isArray(attachments) ? attachments : [];
  const valid = list.filter((h) => parseMediaHandle(h));
  if (valid.length === 0) return '';
  return `
    <div class="mt-bubble-strip" aria-label="Attached media">
      ${valid
        .map((handle) => {
          const thumb = mediaHandleToThumbUrl(handle);
          const full = mediaHandleToFullUrl(handle);
          const shortId = parseMediaHandle(handle).slice(0, 8);
          return `
            <a class="mt-bubble-thumb" href="${escapeHtml(full)}" target="_blank" rel="noopener" title="${escapeHtml(handle)}">
              <img src="${escapeHtml(thumb)}" alt="Attachment ${escapeHtml(shortId)}" loading="lazy">
            </a>
          `;
        })
        .join('')}
    </div>
  `;
}

export function extractMediaFilesFromTransfer(dt) {
  if (!dt) return [];
  const files = [];
  if (dt.items && dt.items.length > 0) {
    for (const item of Array.from(dt.items)) {
      if (item && item.kind === 'file') {
        const f = typeof item.getAsFile === 'function' ? item.getAsFile() : null;
        if (f && isSupportedUploadFile(f)) {
          files.push(f);
        }
      }
    }
  }
  if (files.length === 0 && dt.files && dt.files.length > 0) {
    for (const f of Array.from(dt.files)) {
      if (f && isSupportedUploadFile(f)) {
        files.push(f);
      }
    }
  }
  return files;
}

export function isSupportedUploadFile(file) {
  if (!file) return false;
  const type = String(file.type || '').trim();
  if (type && ALLOWED_MIME_RE.test(type)) return true;
  const name = String(file.name || '').toLowerCase();
  return /\.(png|jpe?g|webp|gif|pdf|wav|mp3|webm|mp4)$/.test(name);
}

export function mediaKindBadge(mime, name = '') {
  const m = String(mime || '').toLowerCase().trim();
  const n = String(name || '').toLowerCase().trim();
  if (m.startsWith('audio/') || /\.(wav|mp3)$/.test(n)) {
    return { kind: 'audio', label: 'AUDIO' };
  }
  if (m.startsWith('video/') || /\.(mp4|webm)$/.test(n)) {
    return { kind: 'video', label: 'VIDEO' };
  }
  if (m === 'application/pdf' || /\.pdf$/.test(n)) {
    return { kind: 'pdf', label: 'PDF' };
  }
  if (m.startsWith('image/') || /\.(png|jpe?g|webp|gif)$/.test(n)) {
    return { kind: 'image', label: 'IMG' };
  }
  return { kind: 'file', label: 'FILE' };
}

export async function downscaleImageFile(file, maxEdge = MAX_IMAGE_EDGE) {
  const origType = String(file?.type || '').trim() || 'application/octet-stream';
  const origName = String(file?.name || 'pasted-image.png').replace(/[\r\n]/g, '');
  if (
    !RASTER_RESIZE_RE.test(origType) ||
    typeof createImageBitmap !== 'function' ||
    typeof document === 'undefined'
  ) {
    return { blob: file, mime: origType, name: origName };
  }
  let bitmap = null;
  try {
    bitmap = await createImageBitmap(file);
    const sw = bitmap.width || 0;
    const sh = bitmap.height || 0;
    if (sw <= 0 || sh <= 0) {
      return { blob: file, mime: origType, name: origName };
    }
    let dw = sw;
    let dh = sh;
    if (sw > maxEdge || sh > maxEdge) {
      if (sw >= sh) {
        dw = maxEdge;
        dh = Math.max(1, Math.round((sh * maxEdge) / sw));
      } else {
        dh = maxEdge;
        dw = Math.max(1, Math.round((sw * maxEdge) / sh));
      }
    }
    const canvas = document.createElement('canvas');
    canvas.width = dw;
    canvas.height = dh;
    const ctx = canvas.getContext('2d');
    if (!ctx) {
      return { blob: file, mime: origType, name: origName };
    }
    ctx.drawImage(bitmap, 0, 0, dw, dh);
    const keepPNG = origType === 'image/png' && (file.size || 0) <= 512 * 1024;
    const targetMime = keepPNG ? 'image/png' : 'image/jpeg';
    const quality = targetMime === 'image/jpeg' ? 0.86 : undefined;
    const encoded = await new Promise((resolve) => canvas.toBlob(resolve, targetMime, quality));
    if (!encoded) {
      return { blob: file, mime: origType, name: origName };
    }
    return { blob: encoded, mime: encoded.type || targetMime, name: origName };
  } catch (_) {
    return { blob: file, mime: origType, name: origName };
  } finally {
    if (bitmap && typeof bitmap.close === 'function') {
      bitmap.close();
    }
  }
}

export async function uploadMediaFile(file, opts = {}) {
  const fetchFn = opts.fetch || ((...args) => window.fetch(...args));
  const prepared = await downscaleImageFile(file, opts.maxEdge || MAX_IMAGE_EDGE);
  const isPrivate = Boolean(opts.private || opts.sensitivity === 'private');
  const url = isPrivate ? '/api/media?private=1' : '/api/media';
  const headers = {
    'Content-Type': prepared.mime || 'application/octet-stream',
    'X-Media-Name': prepared.name || 'upload',
  };
  if (isPrivate) {
    headers['X-Media-Sensitivity'] = 'private';
  }
  const res = await fetchFn(url, {
    method: 'POST',
    credentials: 'same-origin',
    headers,
    body: prepared.blob,
  });
  let data = null;
  try {
    data = await res.json();
  } catch (_) {
    data = null;
  }
  if (!res.ok || !data?.ok || !data?.handle) {
    throw new Error(data?.error || `Media upload failed (${res.status}).`);
  }
  return {
    handle: String(data.handle),
    sha256: String(data.sha256 || parseMediaHandle(data.handle)),
    mime: String(data.mime || prepared.mime),
    bytes: Number(data.bytes || 0),
    width: Number(data.width || 0),
    height: Number(data.height || 0),
    thumb_url: String(data.thumb_url || mediaHandleToThumbUrl(data.handle)),
    url: String(data.url || mediaHandleToFullUrl(data.handle)),
    name: prepared.name,
    sensitivity: String(data.sensitivity || (isPrivate ? 'private' : 'normal')),
  };
}

export async function updateMediaSensitivity(sha256, sensitivity, opts = {}) {
  const clean = String(sha256 || '').trim();
  if (!/^[0-9a-f]{64}$/.test(clean)) {
    throw new Error('Invalid media sha256.');
  }
  const next = sensitivity === 'private' ? 'private' : 'normal';
  const fetchFn = opts.fetch || ((...args) => window.fetch(...args));
  const res = await fetchFn(`/api/media/${clean}`, {
    method: 'PATCH',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ sensitivity: next }),
  });
  let data = null;
  try {
    data = await res.json();
  } catch (_) {
    data = null;
  }
  if (!res.ok || !data?.ok) {
    throw new Error(data?.error || `Could not update media privacy (${res.status}).`);
  }
  return String(data.sensitivity || next);
}

export function attachMediaTray({
  formEl,
  inputEl,
  traySlotEl,
  attachBtnEl,
  onChange,
  onError,
  fetchFn,
}) {
  if (!formEl || !inputEl || !traySlotEl) {
    return {
      getAttachments: () => [],
      getHandles: () => [],
      clear: () => {},
      hasPending: () => false,
      stageFiles: async () => {},
      destroy: () => {},
    };
  }

  let items = [];
  let pendingUploads = 0;
  let dragDepth = 0;
  let destroyed = false;

  const fileInput = document.createElement('input');
  fileInput.type = 'file';
  fileInput.accept = 'image/*,application/pdf,audio/*,video/*';
  fileInput.multiple = true;
  fileInput.hidden = true;
  fileInput.setAttribute('aria-hidden', 'true');
  formEl.appendChild(fileInput);

  function emitChange() {
    renderTray();
    if (typeof onChange === 'function') {
      onChange(items.slice(), pendingUploads > 0);
    }
  }

  function reportError(msg) {
    if (typeof onError === 'function') {
      onError(String(msg || 'Could not attach media.'));
    }
  }

  function renderTray() {
    if (!traySlotEl) return;
    if (items.length === 0 && pendingUploads === 0) {
      traySlotEl.innerHTML = '';
      traySlotEl.hidden = true;
      return;
    }
    traySlotEl.hidden = false;
    const chipsHtml = items
      .map((item) => {
        const badge = mediaKindBadge(item.mime, item.name);
        const isImg = badge.kind === 'image';
        const isPrivate = item.sensitivity === 'private';
        const label = item.name || item.sha256.slice(0, 8);
        return `
          <div class="mt-chip${isPrivate ? ' is-private' : ''}" data-mt-handle="${escapeHtml(item.handle)}">
            ${
              isImg
                ? `<img class="mt-chip-img" src="${escapeHtml(item.thumb_url)}" alt="${escapeHtml(label)}">`
                : `<div class="mt-chip-media mt-chip-${escapeHtml(badge.kind)}">
                     <span class="mt-chip-badge">${escapeHtml(badge.label)}</span>
                     <span class="mt-chip-file">${escapeHtml(label)}</span>
                   </div>`
            }
            <button
              type="button"
              class="mt-chip-lock${isPrivate ? ' is-active' : ''}"
              data-mt-lock="${escapeHtml(item.handle)}"
              aria-pressed="${isPrivate ? 'true' : 'false'}"
              title="${isPrivate ? 'Keep Private (Local Only): blocked from cloud models' : 'Click to keep private (Local Only)'}"
            >${isPrivate ? '&#128274; Local only' : '&#128275; Local only'}</button>
            <button
              type="button"
              class="mt-chip-remove"
              data-mt-remove="${escapeHtml(item.handle)}"
              aria-label="Remove attachment ${escapeHtml(label)}"
              title="Remove attachment"
            >&times;</button>
          </div>
        `;
      })
      .join('');
    const pendingHtml =
      pendingUploads > 0
        ? `<div class="mt-chip is-uploading"><span class="mt-chip-file">Uploading...</span></div>`
        : '';
    traySlotEl.innerHTML = `<div class="mt-tray" role="list" aria-label="Staged attachments">${chipsHtml}${pendingHtml}</div>`;
    for (const btn of traySlotEl.querySelectorAll('[data-mt-remove]')) {
      btn.addEventListener('click', () => {
        const target = btn.dataset.mtRemove;
        items = items.filter((it) => it.handle !== target);
        emitChange();
      });
    }
    for (const btn of traySlotEl.querySelectorAll('[data-mt-lock]')) {
      btn.addEventListener('click', async () => {
        const target = btn.dataset.mtLock;
        const item = items.find((it) => it.handle === target);
        if (!item) return;
        const next = item.sensitivity === 'private' ? 'normal' : 'private';
        btn.disabled = true;
        try {
          item.sensitivity = await updateMediaSensitivity(item.sha256, next, { fetch: fetchFn });
          emitChange();
        } catch (err) {
          btn.disabled = false;
          reportError(err?.message || 'Could not toggle Local only privacy lock.');
        }
      });
    }
  }

  async function stageFiles(fileList) {
    const files = Array.from(fileList || []).filter(Boolean);
    if (files.length === 0) return;
    for (const file of files) {
      if (destroyed) return;
      if (!isSupportedUploadFile(file)) {
        reportError(`Unsupported file type: ${file.name || file.type || 'unknown'}`);
        continue;
      }
      if (items.length + pendingUploads >= MAX_MEDIA_TRAY_ITEMS) {
        reportError(`At most ${MAX_MEDIA_TRAY_ITEMS} attachments can be staged per message.`);
        break;
      }
      pendingUploads += 1;
      emitChange();
      try {
        const uploaded = await uploadMediaFile(file, { fetch: fetchFn });
        if (destroyed) return;
        if (!items.some((it) => it.handle === uploaded.handle)) {
          items.push(uploaded);
        }
      } catch (err) {
        reportError(err?.message || 'Upload failed.');
      } finally {
        pendingUploads = Math.max(0, pendingUploads - 1);
        if (!destroyed) emitChange();
      }
    }
  }

  function handlePaste(e) {
    const mediaFiles = extractMediaFilesFromTransfer(e.clipboardData);
    if (mediaFiles.length === 0) return;
    e.preventDefault();
    stageFiles(mediaFiles);
  }

  function handleDragEnter(e) {
    if (!e.dataTransfer || !Array.from(e.dataTransfer.types || []).includes('Files')) return;
    e.preventDefault();
    dragDepth += 1;
    formEl.classList.add('is-dragover');
  }

  function handleDragOver(e) {
    if (!e.dataTransfer || !Array.from(e.dataTransfer.types || []).includes('Files')) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = 'copy';
    formEl.classList.add('is-dragover');
  }

  function handleDragLeave(e) {
    dragDepth = Math.max(0, dragDepth - 1);
    if (dragDepth === 0) {
      formEl.classList.remove('is-dragover');
    }
  }

  function handleDrop(e) {
    const mediaFiles = extractMediaFilesFromTransfer(e.dataTransfer);
    dragDepth = 0;
    formEl.classList.remove('is-dragover');
    if (mediaFiles.length === 0) return;
    e.preventDefault();
    e.stopPropagation();
    stageFiles(mediaFiles);
  }

  function handleAttachClick() {
    fileInput.value = '';
    fileInput.click();
  }

  function handleFileChange() {
    if (fileInput.files && fileInput.files.length > 0) {
      stageFiles(fileInput.files);
    }
  }

  inputEl.addEventListener('paste', handlePaste);
  formEl.addEventListener('dragenter', handleDragEnter);
  formEl.addEventListener('dragover', handleDragOver);
  formEl.addEventListener('dragleave', handleDragLeave);
  formEl.addEventListener('drop', handleDrop);
  fileInput.addEventListener('change', handleFileChange);
  attachBtnEl?.addEventListener('click', handleAttachClick);

  renderTray();

  return {
    getAttachments: () => items.slice(),
    getHandles: () => items.map((it) => it.handle),
    hasPending: () => pendingUploads > 0,
    clear: () => {
      items = [];
      emitChange();
    },
    stageFiles,
    destroy: () => {
      destroyed = true;
      inputEl.removeEventListener('paste', handlePaste);
      formEl.removeEventListener('dragenter', handleDragEnter);
      formEl.removeEventListener('dragover', handleDragOver);
      formEl.removeEventListener('dragleave', handleDragLeave);
      formEl.removeEventListener('drop', handleDrop);
      fileInput.removeEventListener('change', handleFileChange);
      attachBtnEl?.removeEventListener('click', handleAttachClick);
      fileInput.remove();
    },
  };
}
