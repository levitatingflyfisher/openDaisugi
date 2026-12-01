import test from 'node:test';
import assert from 'node:assert/strict';
import {
  extractEventAttachments,
  extractMediaFilesFromTransfer,
  isSupportedUploadFile,
  mediaHandleToFullUrl,
  mediaHandleToThumbUrl,
  parseMediaHandle,
  renderAttachmentStripHtml,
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
