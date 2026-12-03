import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';
import { createRequire } from 'node:module';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const require = createRequire(import.meta.url);
const faceScanner = require('./face-scanner.js');

const {
  HUMAN_CDN_BASE,
  createHumanInstance,
  evaluateFaceFrame,
  hasEyeBlinkGesture,
  createBlinkTracker,
  averageEmbeddings,
  cropFaceThumbDataURL,
  buildInitialScannerState,
  resetSharedPhoneState,
  validateEnrollmentDraft
} = faceScanner;

function makeReadyFace(embedding = [1, 0, 0, 0], overrides = {}) {
  return {
    box: [180, 90, 220, 260],
    boxScore: 0.92,
    embedding,
    ...overrides
  };
}

test('exports UMD global and required public interface', () => {
  assert.equal(HUMAN_CDN_BASE, 'https://cdn.jsdelivr.net/npm/@vladmandic/human@3.3.6');
  assert.equal(globalThis.HaaziriFace, faceScanner);
  assert.equal(typeof createHumanInstance, 'function');
  assert.equal(typeof evaluateFaceFrame, 'function');
  assert.equal(typeof hasEyeBlinkGesture, 'function');
  assert.equal(typeof createBlinkTracker, 'function');
  assert.equal(typeof averageEmbeddings, 'function');
  assert.equal(typeof cropFaceThumbDataURL, 'function');
  assert.equal(typeof buildInitialScannerState, 'function');
  assert.equal(typeof resetSharedPhoneState, 'function');
  assert.equal(typeof validateEnrollmentDraft, 'function');
});

test('evaluateFaceFrame enforces no_face, quality thresholds, and multi-face crowding guard', () => {
  assert.deepEqual(evaluateFaceFrame({ face: [] }, 640, 480), {
    status: 'no_face',
    face: null,
    boxRatio: 0
  });

  // Small distant face (120 / 640 = 0.1875 < 0.22)
  const smallEval = evaluateFaceFrame({ face: [makeReadyFace([1, 0], { box: [200, 100, 120, 140] })] }, 640, 480);
  assert.equal(smallEval.status, 'poor_quality');
  assert.ok(smallEval.boxRatio < 0.22);

  // Low boxScore (< 0.75)
  const lowScoreEval = evaluateFaceFrame({ face: [makeReadyFace([1, 0], { boxScore: 0.70 })] }, 640, 480);
  assert.equal(lowScoreEval.status, 'poor_quality');

  // Clear primary face
  const readyEval = evaluateFaceFrame({ face: [makeReadyFace()] }, 640, 480);
  assert.equal(readyEval.status, 'ready');
  assert.ok(readyEval.boxRatio >= 0.22);

  // Two large clear faces (bystander boxScore >= 0.65 and width >= 0.14 * 640 = 89.6)
  const multiEval = evaluateFaceFrame({
    face: [
      makeReadyFace(),
      makeReadyFace([0, 1, 0, 0], { box: [420, 110, 100, 120], boxScore: 0.68 })
    ]
  }, 640, 480);
  assert.equal(multiEval.status, 'multiple_faces');

  // Tiny or low-confidence background noise should not trigger multiple_faces
  const ignoreNoiseEval = evaluateFaceFrame({
    face: [
      makeReadyFace(),
      { box: [10, 10, 60, 70], boxScore: 0.85 },
      { box: [500, 10, 110, 120], boxScore: 0.45 }
    ]
  }, 640, 480);
  assert.equal(ignoreNoiseEval.status, 'ready');
});

test('hasEyeBlinkGesture recognizes both object and string blink gestures', () => {
  const face = makeReadyFace();
  assert.equal(hasEyeBlinkGesture(face, [{ iris: 0, gesture: 'blink left eye' }]), true);
  assert.equal(hasEyeBlinkGesture(face, [{ face: '0', gesture: 'Blink Right Eye' }]), true);
  assert.equal(hasEyeBlinkGesture(face, ['blink left eye']), true);
  assert.equal(hasEyeBlinkGesture(face, ['blink right eye']), true);
  assert.equal(hasEyeBlinkGesture(face, [{ gesture: 'facing center' }, { gesture: 'mouth open' }]), false);
  assert.equal(hasEyeBlinkGesture(face, []), false);
  assert.equal(hasEyeBlinkGesture(face, null), false);
});

test('createBlinkTracker rejects static photos with 20 consecutive non-blinking ready frames', () => {
  const tracker = createBlinkTracker(6000);
  const evalReady = evaluateFaceFrame({ face: [makeReadyFace([1, 0, 0, 0])] }, 640, 480);

  for (let i = 0; i < 20; i++) {
    const res = tracker.step(evalReady, [{ gesture: 'facing center' }], 100 + i * 100);
    assert.equal(res.state, 'wait_blink');
    assert.equal(res.embedding, undefined);
  }
});

test('createBlinkTracker rejects incomplete blink when eyes close and never reopen before window expires', () => {
  const tracker = createBlinkTracker(6000);
  const evalReady = evaluateFaceFrame({ face: [makeReadyFace([1, 0, 0, 0])] }, 640, 480);

  assert.equal(tracker.step(evalReady, [], 100).state, 'wait_blink');
  assert.equal(tracker.step(evalReady, [{ iris: 0, gesture: 'blink left eye' }], 500).state, 'blinking');
  assert.equal(tracker.step(evalReady, [{ iris: 0, gesture: 'blink left eye' }], 3000).state, 'blinking');

  // Window expires while still blinking (never reopened)
  const expired = tracker.step(evalReady, [{ iris: 0, gesture: 'blink left eye' }], 6600);
  assert.notEqual(expired.state, 'verified');
  assert.equal(expired.state, 'searching');

  // Subsequent open-eye frame must restart wait_blink instead of completing expired blink
  const postExpiry = tracker.step(evalReady, [], 6800);
  assert.equal(postExpiry.state, 'wait_blink');
  assert.equal(postExpiry.embedding, undefined);
});

test('createBlinkTracker requires open eyes before blinking and verifies valid open->blink->open sequence', () => {
  const tracker = createBlinkTracker(6000);
  const open1 = evaluateFaceFrame({ face: [makeReadyFace(new Float32Array([1, 0, 0, 0]))] }, 640, 480);
  const open2 = evaluateFaceFrame({ face: [makeReadyFace([0.9, 0.1, 0, 0])] }, 640, 480);

  // Starting mid-blink cannot progress until open eyes are observed first
  assert.equal(tracker.step(open1, [{ gesture: 'blink left eye' }], 50).state, 'searching');

  assert.equal(tracker.step(open1, [], 100).state, 'wait_blink');
  assert.equal(tracker.step(open1, [{ iris: 0, gesture: 'blink left eye' }], 500).state, 'blinking');

  const verified = tracker.step(open2, [{ gesture: 'facing center' }], 900);
  assert.equal(verified.state, 'verified');
  assert.ok(Array.isArray(verified.embedding));
  assert.equal(verified.embedding.length, 4);

  // Normalized mean of [1,0,0,0] and [0.9,0.1,0,0] -> [0.95, 0.05, 0, 0] / sqrt(0.905)
  const norm = Math.sqrt(0.95 * 0.95 + 0.05 * 0.05);
  assert.ok(Math.abs(verified.embedding[0] - 0.95 / norm) < 1e-6);
  assert.ok(Math.abs(verified.embedding[1] - 0.05 / norm) < 1e-6);
  const totalNorm = Math.sqrt(verified.embedding.reduce((acc, v) => acc + v * v, 0));
  assert.ok(Math.abs(totalNorm - 1.0) < 1e-6);
});

test('createBlinkTracker resets blink progress on multiple_faces so bystander cannot complete blink', () => {
  const tracker = createBlinkTracker(6000);
  const readyEval = evaluateFaceFrame({ face: [makeReadyFace([1, 0, 0, 0])] }, 640, 480);
  const multiEval = evaluateFaceFrame({
    face: [
      makeReadyFace([1, 0, 0, 0]),
      makeReadyFace([0, 1, 0, 0], { box: [410, 100, 110, 130], boxScore: 0.72 })
    ]
  }, 640, 480);

  assert.equal(tracker.step(readyEval, [], 100).state, 'wait_blink');
  assert.equal(tracker.step(readyEval, [{ gesture: 'blink right eye' }], 400).state, 'blinking');

  const crowded = tracker.step(multiEval, [{ gesture: 'blink right eye' }], 600);
  assert.equal(crowded.reason, 'multiple_faces');
  assert.notEqual(crowded.state, 'verified');

  // Next single open-eye frame must start over at wait_blink, never jump to verified
  const afterCrowd = tracker.step(readyEval, [], 800);
  assert.equal(afterCrowd.state, 'wait_blink');
  assert.equal(afterCrowd.embedding, undefined);
});

test('averageEmbeddings computes L2-normalized element-wise mean', () => {
  const avg = averageEmbeddings([
    new Float32Array([3, 0, 0]),
    [1, 2, 0]
  ]);
  // Mean is [2, 1, 0], norm is sqrt(5)
  assert.equal(avg.length, 3);
  assert.ok(Math.abs(avg[0] - 2 / Math.sqrt(5)) < 1e-6);
  assert.ok(Math.abs(avg[1] - 1 / Math.sqrt(5)) < 1e-6);
  assert.equal(avg[2], 0);
  assert.deepEqual(averageEmbeddings([]), []);
});

test('cropFaceThumbDataURL returns padded square JPEG data URL when canvas is available', () => {
  const prevDoc = globalThis.document;
  let drawArgs = null;
  let toDataUrlArgs = null;
  globalThis.document = {
    createElement(tag) {
      assert.equal(tag, 'canvas');
      return {
        width: 0,
        height: 0,
        getContext() {
          return {
            drawImage(...args) {
              drawArgs = args;
            }
          };
        },
        toDataURL(mime, quality) {
          toDataUrlArgs = [mime, quality];
          return 'data:image/jpeg;base64,/9j/mock';
        }
      };
    }
  };
  try {
    const out = cropFaceThumbDataURL({ videoWidth: 640, videoHeight: 480 }, [200, 100, 160, 200], 96, 0.78);
    assert.equal(out, 'data:image/jpeg;base64,/9j/mock');
    assert.deepEqual(toDataUrlArgs, ['image/jpeg', 0.78]);
    assert.ok(drawArgs);
    // Square crop: sw === sh, destination 96x96
    assert.equal(drawArgs[3], drawArgs[4]);
    assert.ok(drawArgs[3] > 200);
    assert.equal(drawArgs[7], 96);
    assert.equal(drawArgs[8], 96);
  } finally {
    if (prevDoc === undefined) delete globalThis.document;
    else globalThis.document = prevDoc;
  }
});

test('buildInitialScannerState and resetSharedPhoneState manage shared-phone mode and cleanup', () => {
  const initFace = buildInitialScannerState(2);
  assert.equal(initFace.mode, 'face');
  assert.equal(initFace.enrolledFaceCount, 2);
  assert.equal(initFace.selectedWorkerId, '');
  assert.equal(initFace.verifiedFaceEmbedding, null);
  assert.equal(initFace.pinValue, '');

  const initManual = buildInitialScannerState(0);
  assert.equal(initManual.mode, 'manual');
  assert.equal(initManual.enrolledFaceCount, 0);

  const dirty = {
    mode: 'manual',
    enrolledFaceCount: 3,
    selectedWorkerId: '201',
    verifiedFaceEmbedding: [0.1, 0.2],
    pinValue: '4321'
  };
  assert.deepEqual(resetSharedPhoneState(dirty), {
    mode: 'face',
    enrolledFaceCount: 3,
    selectedWorkerId: '',
    verifiedFaceEmbedding: null,
    pinValue: ''
  });
  // Must not mutate input object and must support numeric count directly
  assert.equal(dirty.selectedWorkerId, '201');
  assert.deepEqual(resetSharedPhoneState(0), {
    mode: 'manual',
    enrolledFaceCount: 0,
    selectedWorkerId: '',
    verifiedFaceEmbedding: null,
    pinValue: ''
  });

  // Repeated shared-phone resets in a loop must preserve enrolledFaceCount and stay in face mode
  let loopState = buildInitialScannerState(2);
  for (let i = 0; i < 2; i++) {
    loopState = {
      ...loopState,
      mode: 'manual',
      selectedWorkerId: `worker-${i}`,
      verifiedFaceEmbedding: [0.5, 0.5],
      pinValue: '1234'
    };
    loopState = resetSharedPhoneState(loopState);
    assert.deepEqual(loopState, {
      mode: 'face',
      enrolledFaceCount: 2,
      selectedWorkerId: '',
      verifiedFaceEmbedding: null,
      pinValue: ''
    });
  }
});

test('classic browser script evaluation attaches globalThis.HaaziriFace without CommonJS module', () => {
  const code = fs.readFileSync(path.join(__dirname, 'face-scanner.js'), 'utf8');
  const sandbox = {};
  sandbox.globalThis = sandbox;
  sandbox.window = sandbox;
  vm.runInNewContext(code, sandbox);

  assert.equal(sandbox.HaaziriFace.HUMAN_CDN_BASE, HUMAN_CDN_BASE);
  assert.equal(typeof sandbox.HaaziriFace.createBlinkTracker, 'function');

  // Verify exact ratio boundary (14 / 100 === 0.14) triggers multiple_faces
  const exactBoundary = sandbox.HaaziriFace.evaluateFaceFrame({
    face: [
      makeReadyFace([1, 0], { box: [20, 10, 30, 40] }),
      makeReadyFace([0, 1], { box: [60, 10, 14, 20], boxScore: 0.65 })
    ]
  }, 100, 100);
  assert.equal(exactBoundary.status, 'multiple_faces');
  assert.equal(typeof sandbox.HaaziriFace.validateEnrollmentDraft, 'function');
});

test('validateEnrollmentDraft enforces captured embedding and backup PIN rules', () => {
  assert.deepEqual(
    validateEnrollmentDraft({ hasExistingPin: true, backupPin: '4321', hasEmbedding: false }),
    { ok: false, errorKey: 'NO_FACE_CAPTURED' }
  );
  assert.deepEqual(
    validateEnrollmentDraft({ hasExistingPin: false, backupPin: '', hasEmbedding: true }),
    { ok: false, errorKey: 'BACKUP_PIN_REQUIRED' }
  );
  assert.deepEqual(
    validateEnrollmentDraft({ hasExistingPin: false, backupPin: '   ', hasEmbedding: true }),
    { ok: false, errorKey: 'BACKUP_PIN_REQUIRED' }
  );
  assert.deepEqual(
    validateEnrollmentDraft({ hasExistingPin: false, backupPin: '12', hasEmbedding: true }),
    { ok: false, errorKey: 'INVALID_BACKUP_PIN' }
  );
  assert.deepEqual(
    validateEnrollmentDraft({ hasExistingPin: true, backupPin: 'abcd', hasEmbedding: true }),
    { ok: false, errorKey: 'INVALID_BACKUP_PIN' }
  );
  assert.deepEqual(
    validateEnrollmentDraft({ hasExistingPin: true, backupPin: '1234567', hasEmbedding: true }),
    { ok: false, errorKey: 'INVALID_BACKUP_PIN' }
  );
  assert.deepEqual(
    validateEnrollmentDraft({ hasExistingPin: true, backupPin: '', hasEmbedding: true }),
    { ok: true }
  );
  assert.deepEqual(
    validateEnrollmentDraft({ hasExistingPin: false, backupPin: '4321', hasEmbedding: true }),
    { ok: true }
  );
  assert.deepEqual(
    validateEnrollmentDraft({ hasExistingPin: true, backupPin: '123456', hasEmbedding: true }),
    { ok: true }
  );
});

test('service worker preserves existing listeners and caches Human CDN GET requests only', async () => {
  const swCode = fs.readFileSync(path.join(__dirname, '..', 'sw.js'), 'utf8');
  const listeners = {};
  const cacheStore = new Map();
  let networkCalls = 0;

  const fakeCache = {
    async match(req) {
      return cacheStore.get(req.url) || undefined;
    },
    async put(req, res) {
      cacheStore.set(req.url, res);
    }
  };

  const sandbox = {
    self: {
      addEventListener(type, fn) {
        listeners[type] = fn;
      },
      skipWaiting() {},
      clients: { claim() {}, matchAll: async () => [] },
      registration: { showNotification: async () => {} }
    },
    caches: {
      async open(name) {
        assert.equal(name, 'haaziri-face-models-v1');
        return fakeCache;
      }
    },
    async fetch(req) {
      networkCalls++;
      const ok = !req.url.includes('fail');
      return {
        ok,
        status: ok ? 200 : 500,
        clone() {
          return { ...this };
        }
      };
    }
  };

  vm.runInNewContext(swCode, sandbox);
  assert.equal(typeof listeners.install, 'function');
  assert.equal(typeof listeners.activate, 'function');
  assert.equal(typeof listeners.push, 'function');
  assert.equal(typeof listeners.notificationclick, 'function');
  assert.equal(typeof listeners.fetch, 'function');

  // App API route must NOT be intercepted
  let responded = false;
  listeners.fetch({
    request: { method: 'GET', url: 'https://haaziri.app/api/workspaces/APEX-882' },
    respondWith() { responded = true; }
  });
  assert.equal(responded, false);

  // Human CDN GET miss -> fetches and caches
  const modelUrl = 'https://cdn.jsdelivr.net/npm/@vladmandic/human@3.3.6/models/blazeface.json';
  let responsePromise = null;
  listeners.fetch({
    request: { method: 'GET', url: modelUrl },
    respondWith(p) { responsePromise = p; }
  });
  assert.ok(responsePromise);
  const firstRes = await responsePromise;
  assert.equal(firstRes.status, 200);
  assert.equal(networkCalls, 1);
  assert.ok(cacheStore.has(modelUrl));

  // Second request -> served from cache without hitting network
  responsePromise = null;
  listeners.fetch({
    request: { method: 'GET', url: modelUrl },
    respondWith(p) { responsePromise = p; }
  });
  const cachedRes = await responsePromise;
  assert.equal(cachedRes.status, 200);
  assert.equal(networkCalls, 1);

  // Non-ok response must NOT be cached
  const failUrl = 'https://cdn.jsdelivr.net/npm/@vladmandic/human@3.3.6/models/fail.json';
  listeners.fetch({
    request: { method: 'GET', url: failUrl },
    respondWith(p) { responsePromise = p; }
  });
  const failRes = await responsePromise;
  assert.equal(failRes.status, 500);
  assert.equal(cacheStore.has(failUrl), false);
});
