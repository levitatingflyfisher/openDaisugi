import test from 'node:test';
import assert from 'node:assert/strict';
import {
  extractEventAttachments,
  extractMediaFilesFromTransfer,
  isSupportedUploadFile,
  mediaHandleToFullUrl,
  mediaHandleToThumbUrl,
  mediaKindBadge,
  parseMediaHandle,
  renderAttachmentStripHtml,
  updateMediaSensitivity,
  uploadMediaFile,
} from '../core/media_tray.js';

const GOOD_HEX = 'a'.repeat(64);
const GOOD_HANDLE = `media://sha256:${GOOD_HEX}`;

test('parseMediaHandle and URL helpers strictly enforce 64-hex sha256 handles', () => {
  assert.equal(parseMediaHandle(GOOD_HANDLE), GOOD_HEX);
  assert.equal(mediaHandleToThumbUrl(GOOD_HANDLE), `/api/media/${GOOD_HEX}?thumb=1`);
  assert.equal(mediaHandleToFullUrl(GOOD_HANDLE), `/api/media/${GOOD_HEX}`);

  for (const bad of [
    '',
    'media://sha256:../../etc/passwd',
    `media://sha256:${'A'.repeat(64)}`,
    'https://evil.example/img.png',
    'data:image/png;base64,AAAA',
  ]) {
    assert.equal(parseMediaHandle(bad), '');
    assert.equal(mediaHandleToThumbUrl(bad), '');
  }
});

test('renderAttachmentStripHtml emits only same-origin /api/media/<sha256>?thumb=1 images', () => {
  const html = renderAttachmentStripHtml([GOOD_HANDLE, 'javascript:alert(1)', 'data:image/png;base64,abc']);
  assert.ok(html.includes(`/api/media/${GOOD_HEX}?thumb=1`));
  assert.ok(!html.includes('javascript:'));
  assert.ok(!html.includes('data:image'));
  assert.equal(renderAttachmentStripHtml(['bad-handle']), '');
});

test('extractEventAttachments deduplicates and filters invalid payload entries', () => {
  const got = extractEventAttachments({
    attachments: [GOOD_HANDLE, GOOD_HANDLE, 'invalid', 123],
  });
  assert.deepEqual(got, [GOOD_HANDLE]);
});

test('extractMediaFilesFromTransfer accepts pasted PNG files and rejects SVG/HTML', () => {
  const pngFile = { name: 'clip.png', type: 'image/png', size: 128 };
  const svgFile = { name: 'xss.svg', type: 'image/svg+xml', size: 64 };
  assert.equal(isSupportedUploadFile(pngFile), true);
  assert.equal(isSupportedUploadFile(svgFile), false);

  const got = extractMediaFilesFromTransfer({
    items: [
      { kind: 'file', getAsFile: () => pngFile },
      { kind: 'file', getAsFile: () => svgFile },
      { kind: 'string', getAsFile: () => null },
    ],
  });
  assert.equal(got.length, 1);
  assert.equal(got[0].name, 'clip.png');
});

test('mediaKindBadge distinguishes audio, video, pdf, and image attachments', () => {
  assert.deepEqual(mediaKindBadge('audio/wav', 'note.wav'), { kind: 'audio', label: 'AUDIO' });
  assert.deepEqual(mediaKindBadge('video/mp4', 'demo.mp4'), { kind: 'video', label: 'VIDEO' });
  assert.deepEqual(mediaKindBadge('application/pdf', 'tax.pdf'), { kind: 'pdf', label: 'PDF' });
  assert.deepEqual(mediaKindBadge('image/png', 'shot.png'), { kind: 'image', label: 'IMG' });
});

test('extractMediaFilesFromTransfer accepts audio and video drops cleanly', () => {
  const wav = { name: 'voice.wav', type: 'audio/wav', size: 1024 };
  const mp4 = { name: 'screen.mp4', type: 'video/mp4', size: 4096 };
  const got = extractMediaFilesFromTransfer({ files: [wav, mp4] });
  assert.equal(got.length, 2);
  assert.equal(got[0].name, 'voice.wav');
  assert.equal(got[1].name, 'screen.mp4');
});

test('uploadMediaFile supports private=1 query + X-Media-Sensitivity and updateMediaSensitivity sends PATCH', async () => {
  const calls = [];
  const fakeFetch = async (url, init) => {
    calls.push({ url, init });
    if (init.method === 'POST') {
      return {
        ok: true,
        status: 201,
        json: async () => ({
          ok: true,
          handle: GOOD_HANDLE,
          sha256: GOOD_HEX,
          mime: 'audio/wav',
          bytes: 512,
          sensitivity: 'private',
        }),
      };
    }
    return {
      ok: true,
      status: 200,
      json: async () => ({ ok: true, sensitivity: 'normal' }),
    };
  };

  const uploaded = await uploadMediaFile(
    { name: 'private.wav', type: 'audio/wav', size: 512 },
    { fetch: fakeFetch, private: true },
  );
  assert.equal(uploaded.sensitivity, 'private');
  assert.equal(calls[0].url, '/api/media?private=1');
  assert.equal(calls[0].init.headers['X-Media-Sensitivity'], 'private');

  const next = await updateMediaSensitivity(GOOD_HEX, 'normal', { fetch: fakeFetch });
  assert.equal(next, 'normal');
  assert.equal(calls[1].url, `/api/media/${GOOD_HEX}`);
  assert.equal(calls[1].init.method, 'PATCH');
});
