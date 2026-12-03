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
  validateEnrollmentDraft,
  shouldDefaultToFaceScanner,
  resolveFallbackWorkerRule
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
  assert.equal(typeof shouldDefaultToFaceScanner, 'function');
  assert.equal(typeof resolveFallbackWorkerRule, 'function');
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
  assert.equal(typeof sandbox.HaaziriFace.shouldDefaultToFaceScanner, 'function');
  assert.equal(typeof sandbox.HaaziriFace.resolveFallbackWorkerRule, 'function');
});

test('shouldDefaultToFaceScanner defaults to face mode only when enrolled faces exist', () => {
  assert.equal(shouldDefaultToFaceScanner({ enrolled_face_count: 2 }), true);
  assert.equal(shouldDefaultToFaceScanner({ enrolledFaceCount: 1 }), true);
  assert.equal(shouldDefaultToFaceScanner({ enrolled_face_count: 0 }), false);
  assert.equal(shouldDefaultToFaceScanner({ enrolledFaceCount: 0 }), false);
  assert.equal(shouldDefaultToFaceScanner({}), false);
  assert.equal(shouldDefaultToFaceScanner(null), false);
});

test('resolveFallbackWorkerRule enforces backup PIN or blocks un-PINned face-enrolled workers', () => {
  assert.deepEqual(resolveFallbackWorkerRule({ has_face: true, has_pin: true }), {
    allowSubmit: true,
    requirePin: true,
    blockReason: ''
  });
  assert.deepEqual(resolveFallbackWorkerRule({ has_face: true, has_pin: false }), {
    allowSubmit: false,
    requirePin: true,
    blockReason: 'FACE_OR_OWNER_PIN_REQUIRED'
  });
  assert.deepEqual(resolveFallbackWorkerRule({ has_face: false, has_pin: false }), {
    allowSubmit: true,
    requirePin: false,
    blockReason: ''
  });
  assert.deepEqual(resolveFallbackWorkerRule({ has_face: false, has_pin: true }), {
    allowSubmit: true,
    requirePin: true,
    blockReason: ''
  });
  assert.deepEqual(resolveFallbackWorkerRule({ hasFace: true, hasPin: true }), {
    allowSubmit: true,
    requirePin: true,
    blockReason: ''
  });
  assert.deepEqual(resolveFallbackWorkerRule({ hasFace: true, hasPin: false }), {
    allowSubmit: false,
    requirePin: true,
    blockReason: 'FACE_OR_OWNER_PIN_REQUIRED'
  });
  assert.deepEqual(resolveFallbackWorkerRule({ hasFace: false, hasPin: true }), {
    allowSubmit: true,
    requirePin: true,
    blockReason: ''
  });
  assert.deepEqual(resolveFallbackWorkerRule(null), {
    allowSubmit: true,
    requirePin: false,
    blockReason: ''
  });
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

function bootWorkerFaceHarness(options = {}) {
  const html = fs.readFileSync(path.join(__dirname, '..', 'worker.html'), 'utf8');
  assert.match(html, /<script src="vendor\/face-scanner\.js"><\/script>/);
  const script = html.slice(html.lastIndexOf('<script>') + 8, html.lastIndexOf('</script>'));
  const voiceApi = require(path.join(__dirname, '..', 'worker_voice.js'));

  const makeEl = (id) => {
    const classes = new Set();
    const attrs = {};
    const el = {
      id,
      value: '',
      type: id === 'worker-pin-input' ? 'password' : 'text',
      textContent: '',
      innerHTML: '',
      disabled: false,
      style: {},
      children: [],
      dataset: {},
      srcObject: null,
      readyState: id === 'face-video' ? 2 : 0,
      videoWidth: id === 'face-video' ? 640 : 0,
      videoHeight: id === 'face-video' ? 480 : 0,
      play: async () => {},
      pause: () => {},
      classList: {
        add: (...c) => c.forEach(x => classes.add(x)),
        remove: (...c) => c.forEach(x => classes.delete(x)),
        toggle: (c, force) => {
          const want = force === undefined ? !classes.has(c) : Boolean(force);
          if (want) classes.add(c); else classes.delete(c);
        },
        contains: (c) => classes.has(c)
      },
      setAttribute: (k, v) => { attrs[k] = String(v); },
      getAttribute: (k) => attrs[k] ?? null,
      removeAttribute: (k) => { delete attrs[k]; },
      appendChild: (ch) => { el.children.push(ch); return ch; },
      querySelector: () => null,
      focus: () => {},
      scrollIntoView: () => {}
    };
    return el;
  };

  const els = {};
  const getEl = (id) => (els[id] || (els[id] = makeEl(id)));

  const swRegistrations = [];
  const winListeners = {};
  const docListeners = {};
  const spoken = [];
  const streamsCreated = [];
  const rafQueue = [];
  const pendingTimers = new Map();
  let nextTimerId = 1;
  let perfNowMs = 1000;

  const fakeHuman = options.human || {
    detect: async () => ({ face: [], gesture: [] })
  };
  const faceApi = {
    ...faceScanner,
    createHumanInstance: options.createHumanInstance || (async () => fakeHuman),
    cropFaceThumbDataURL: options.cropFaceThumbDataURL || (() => 'data:image/jpeg;base64,/9j/localcrop')
  };

  const getUserMedia = options.getUserMedia || (async () => {
    let active = true;
    const track = {
      get stopped() { return !active; },
      stop() { active = false; }
    };
    const stream = {
      _track: track,
      getTracks: () => [track]
    };
    streamsCreated.push(stream);
    return stream;
  });

  const speechSynthesis = {
    speaking: false,
    pending: false,
    paused: false,
    cancel: () => {},
    resume: () => {},
    getVoices: () => [],
    speak: (u) => { spoken.push(u.text); }
  };

  const windowObj = {
    location: { search: options.search || '?code=FACE-1' },
    isSecureContext: true,
    speechSynthesis,
    SpeechSynthesisUtterance: function (t) { this.text = t; },
    HaaziriVoice: voiceApi,
    HaaziriFace: faceApi,
    lucide: { createIcons: () => {} },
    addEventListener: (ev, fn) => { winListeners[ev] = fn; }
  };
  windowObj.window = windowObj;

  const ctx = {
    window: windowObj,
    document: {
      documentElement: { lang: 'hi' },
      visibilityState: 'visible',
      getElementById: getEl,
      createElement: () => makeEl('dyn'),
      addEventListener: (ev, fn) => { docListeners[ev] = fn; }
    },
    navigator: {
      mediaDevices: options.noCameraApi ? undefined : { getUserMedia },
      serviceWorker: {
        register: async (scriptUrl, opts) => {
          swRegistrations.push({ scriptUrl, opts });
          return {};
        }
      }
    },
    localStorage: { getItem: () => null, setItem: () => {} },
    fetch: options.fetch,
    FormData: class { constructor() { this.fields = {}; } append(k, v) { this.fields[k] = v; } },
    URLSearchParams,
    SpeechSynthesisUtterance: windowObj.SpeechSynthesisUtterance,
    lucide: windowObj.lucide,
    HaaziriVoice: voiceApi,
    HaaziriFace: faceApi,
    performance: { now: () => perfNowMs },
    requestAnimationFrame: (fn) => { rafQueue.push(fn); return rafQueue.length; },
    cancelAnimationFrame: () => {},
    setInterval: () => 0,
    clearInterval: () => {},
    setTimeout: (fn, ms) => {
      const id = nextTimerId++;
      pendingTimers.set(id, { fn, ms });
      return id;
    },
    clearTimeout: (id) => {
      pendingTimers.delete(id);
    },
    console
  };

  vm.runInNewContext(script, ctx, { filename: 'worker.html' });

  const realSetTimeout = globalThis.setTimeout;
  async function flushMicrotasks(rounds = 2) {
    for (let i = 0; i < rounds; i++) {
      await new Promise(r => realSetTimeout(r, 0));
    }
  }

  async function runNextFrame(advancePerfMs = 200) {
    perfNowMs += advancePerfMs;
    const fn = rafQueue.shift();
    if (fn) {
      await fn();
      await flushMicrotasks();
    }
  }

  function triggerTimersMatching(minMs, maxMs = minMs) {
    for (const [id, entry] of Array.from(pendingTimers.entries())) {
      if (entry.ms >= minMs && entry.ms <= maxMs) {
        pendingTimers.delete(id);
        entry.fn();
      }
    }
  }

  return {
    ctx,
    els,
    spoken,
    swRegistrations,
    streamsCreated,
    winListeners,
    docListeners,
    pendingTimers,
    flushMicrotasks,
    runNextFrame,
    triggerTimersMatching
  };
}

test('worker.html defaults to face mode, completes blink liveness, prevents double-tap, and performs shared-phone reset', async () => {
  const frames = [
    { face: [makeReadyFace([1, 0, 0, 0])], gesture: [] },
    { face: [makeReadyFace([1, 0, 0, 0])], gesture: [{ gesture: 'blink left eye' }] },
    { face: [makeReadyFace([1, 0, 0, 0])], gesture: [] }
  ];
  let frameIdx = 0;
  let identifyCalls = 0;
  let punchCalls = [];
  let resolvePunchFetch = null;

  const harness = bootWorkerFaceHarness({
    human: {
      detect: async () => frames[Math.min(frameIdx++, frames.length - 1)]
    },
    fetch: async (url, init) => {
      const sUrl = String(url);
      if (sUrl.includes('/api/worker/workspace/')) {
        return {
          ok: true,
          status: 200,
          json: async () => ({
            workspace: {
              company_id: 'FACE-1',
              company_name: 'Apex Factory',
              enrolled_face_count: 2,
              geofence: { enabled: false, latitude: 28.5, longitude: 77.2, radius_meters: 150 },
              workers: [
                { worker_id: '101', name: 'Ramesh Kumar', hindi_name: 'रमेश कुमार', has_pin: true, has_face: true },
                { worker_id: '102', name: 'Suresh Verma', hindi_name: 'सुरेश वर्मा', has_pin: false, has_face: true }
              ]
            }
          })
        };
      }
      if (sUrl.includes('/api/worker/identify-face')) {
        identifyCalls++;
        const parsed = JSON.parse(init.body);
        assert.equal(parsed.company_code, 'FACE-1');
        assert.ok(Array.isArray(parsed.embedding) && parsed.embedding.length === 4);
        return {
          ok: true,
          status: 200,
          json: async () => ({
            matched: true,
            worker_id: '101',
            name: 'Ramesh Kumar',
            hindi_name: 'रमेश कुमार',
            face_thumb: 'data:image/jpeg;base64,/9j/ramesh',
            suggested_punch_type: 'OUT',
            has_pin: true
          })
        };
      }
      if (sUrl.includes('/api/worker/punch')) {
        punchCalls.push(init.body.fields);
        return new Promise((resolve) => {
          resolvePunchFetch = () => resolve({
            ok: true,
            status: 200,
            json: async () => ({
              success: true,
              worker_id: '101',
              worker_name_hi: 'रमेश कुमार',
              worker_name_en: 'Ramesh Kumar',
              punch_type: 'OUT',
              time: '18:05',
              gps_available: false,
              distance_meters: -1,
              speech_hi: 'नमस्ते रमेश कुमार जी! आपकी प्रस्थान दर्ज हो गई है।',
              speech_en: 'Ramesh Kumar, Punch out recorded at 18:05.'
            })
          });
        });
      }
      throw new Error('Unexpected fetch URL: ' + sUrl);
    }
  });

  await harness.flushMicrotasks(2);

  // Silent SW registration without push prompts
  assert.equal(harness.swRegistrations.length, 1);
  assert.equal(harness.swRegistrations[0].scriptUrl, '/sw.js');
  assert.equal(harness.swRegistrations[0].opts.scope, '/');

  // Defaulted to face scanner mode, manual & action pad hidden until match
  assert.equal(harness.els['face-scanner-panel'].classList.contains('hidden'), false);
  assert.equal(harness.els['manual-punch-panel'].classList.contains('hidden'), true);
  assert.equal(harness.els['punch-action-wrap'].classList.contains('hidden'), true);
  assert.equal(harness.streamsCreated.length, 1);
  assert.equal(harness.streamsCreated[0]._track.stopped, false);

  // Initial synchronous loop call already processed Frame 0 (open -> wait_blink) and announced once
  assert.equal(harness.els['face-status-banner'].getAttribute('data-scan-state'), 'wait_blink');
  assert.equal(harness.spoken.length, 1);

  // 8-10s low-light tip appears without hanging if no blink yet
  harness.triggerTimersMatching(8000, 10000);
  assert.equal(harness.els['face-lowlight-hint'].classList.contains('hidden'), false);

  // Drive blink -> open frames
  await harness.runNextFrame(); // blink
  assert.equal(harness.els['face-status-banner'].getAttribute('data-scan-state'), 'blinking');
  assert.equal(harness.spoken.length, 1); // Did not repeat voice prompt on blink frame

  await harness.runNextFrame(); // reopen -> verified -> identify-face
  await harness.flushMicrotasks(2);

  assert.equal(identifyCalls, 1);
  // Camera stopped cleanly on match
  assert.equal(harness.streamsCreated[0]._track.stopped, true);
  // Confirmation card + pre-selected OUT + active dominant punch button
  assert.equal(harness.els['face-match-card'].classList.contains('hidden'), false);
  assert.equal(harness.els['punch-action-wrap'].classList.contains('hidden'), false);
  assert.equal(harness.els['match-worker-name'].textContent, 'रमेश कुमार');
  assert.match(harness.els['match-instruction-text'].textContent, /लाल बटन दबाएं/);
  assert.equal(harness.els['mode-tab-out'].getAttribute('aria-checked'), 'true');

  // Rapid double-tap on submitPunch -> only 1 in-flight request, button disabled while in flight
  const p1 = harness.ctx.submitPunch('OUT');
  const p2 = harness.ctx.submitPunch('OUT');
  assert.equal(harness.els['btn-dominant-punch'].disabled, true);
  await harness.flushMicrotasks(4);
  assert.equal(punchCalls.length, 1);
  assert.equal(punchCalls[0].worker_id, '101');
  assert.equal(punchCalls[0].punch_type, 'OUT');
  assert.ok(punchCalls[0].face_embedding);

  resolvePunchFetch();
  await Promise.all([p1, p2]);
  await harness.flushMicrotasks(6);

  assert.equal(harness.els['btn-dominant-punch'].disabled, false);
  assert.equal(harness.els['result-modal'].classList.contains('hidden'), false);
  assert.match(harness.els['btn-modal-close'].textContent, /अगला कर्मचारी/);
  assert.equal(harness.els['modal-countdown'].classList.contains('hidden'), false);

  // Tapping "Hear confirmation" pauses 5s auto-reset countdown
  harness.ctx.replayLastSpeech();
  assert.match(harness.els['modal-countdown'].textContent, /रुका हुआ|paused/);

  // Closing modal triggers shared-phone reset and restarts scanner for Worker 2
  harness.ctx.closeResultModal();
  await harness.flushMicrotasks(10);
  assert.equal(harness.els['result-modal'].classList.contains('hidden'), true);
  assert.equal(harness.els['face-match-card'].classList.contains('hidden'), true);
  assert.equal(harness.els['punch-action-wrap'].classList.contains('hidden'), true);
  assert.equal(harness.streamsCreated.length, 2);

  // Cleanup camera via pagehide listener
  harness.winListeners.pagehide();
  assert.equal(harness.streamsCreated[1]._track.stopped, true);

  // Language switch updates W_COPY & dynamic UI
  harness.ctx.setLang('en');
  assert.equal(harness.els['txt-switch-to-manual'].textContent, 'Use Name / PIN');
  assert.equal(harness.els['lbl-face-scan-title'].textContent, 'Face Attendance Scanner');
});

test('worker.html shared-phone 5-second auto-reset countdown automatically clears and restarts for Worker 2', async () => {
  const frames = [
    { face: [makeReadyFace([1, 0, 0, 0])], gesture: [] },
    { face: [makeReadyFace([1, 0, 0, 0])], gesture: [{ gesture: 'blink right eye' }] },
    { face: [makeReadyFace([1, 0, 0, 0])], gesture: [] }
  ];
  let idx = 0;

  const harness = bootWorkerFaceHarness({
    cropFaceThumbDataURL: () => '',
    human: { detect: async () => frames[Math.min(idx++, frames.length - 1)] },
    fetch: async (url) => {
      const sUrl = String(url);
      if (sUrl.includes('/api/worker/workspace/')) {
        return {
          ok: true,
          status: 200,
          json: async () => ({
            workspace: {
              company_id: 'FACE-1',
              company_name: 'Apex Factory',
              enrolled_face_count: 1,
              geofence: { enabled: false },
              workers: [
                { worker_id: '101', name: 'Ramesh Kumar', hindi_name: 'रमेश कुमार', has_pin: true, has_face: true }
              ]
            }
          })
        };
      }
      if (sUrl.includes('/api/worker/identify-face')) {
        return {
          ok: true,
          status: 200,
          json: async () => ({
            matched: true,
            worker_id: '101',
            name: 'Ramesh Kumar',
            hindi_name: 'रमेश कुमार',
            face_thumb: '',
            suggested_punch_type: 'IN',
            has_pin: true
          })
        };
      }
      if (sUrl.includes('/api/worker/punch')) {
        return {
          ok: true,
          status: 200,
          json: async () => ({
            success: true,
            worker_id: '101',
            worker_name_hi: 'रमेश कुमार',
            worker_name_en: 'Ramesh Kumar',
            punch_type: 'IN',
            time: '08:31',
            gps_available: false,
            distance_meters: -1,
            speech_hi: 'ok',
            speech_en: 'ok'
          })
        };
      }
      throw new Error('Unexpected URL: ' + sUrl);
    }
  });

  await harness.flushMicrotasks(2);
  await harness.runNextFrame(); // blink
  await harness.runNextFrame(); // reopen -> verified
  await harness.flushMicrotasks(2);

  // Initials fallback rendered when face_thumb is empty
  assert.equal(harness.els['match-thumb-box'].textContent, 'RK');
  assert.equal(harness.els['mode-tab-in'].getAttribute('aria-checked'), 'true');

  await harness.ctx.submitPunch('IN');
  await harness.flushMicrotasks(6);
  assert.equal(harness.els['result-modal'].classList.contains('hidden'), false);
  assert.match(harness.els['modal-countdown'].textContent, /5 सेकंड/);

  // Advance 5 x 1000ms ticks -> auto-resets and restarts camera cleanly
  for (let tick = 0; tick < 5; tick++) {
    harness.triggerTimersMatching(1000, 1000);
    await harness.flushMicrotasks(4);
  }
  await harness.flushMicrotasks(8);
  assert.equal(harness.els['result-modal'].classList.contains('hidden'), true);
  assert.equal(harness.els['face-match-card'].classList.contains('hidden'), true);
  assert.equal(harness.streamsCreated.length, 2);

  harness.ctx.stopFaceScanner();
});

test('worker.html fallback enforces backup PIN or blocks un-PINned face-enrolled worker, and recovers from camera denial', async () => {
  let punchCalls = 0;
  const harness = bootWorkerFaceHarness({
    getUserMedia: async () => {
      const err = new Error('Permission denied');
      err.name = 'NotAllowedError';
      throw err;
    },
    fetch: async (url) => {
      const sUrl = String(url);
      if (sUrl.includes('/api/worker/workspace/')) {
        return {
          ok: true,
          status: 200,
          json: async () => ({
            workspace: {
              company_id: 'FACE-1',
              company_name: 'Apex Factory',
              enrolled_face_count: 2,
              geofence: { enabled: false },
              workers: [
                { worker_id: '101', name: 'Ramesh Kumar', hindi_name: 'रमेश कुमार', has_pin: true, has_face: true },
                { worker_id: '102', name: 'Suresh Verma', hindi_name: 'सुरेश वर्मा', has_pin: false, has_face: true },
                { worker_id: '103', name: 'Karan Das', hindi_name: 'करण दास', has_pin: false, has_face: false }
              ]
            }
          })
        };
      }
      if (sUrl.includes('/api/worker/punch')) {
        punchCalls++;
        return {
          ok: true,
          status: 200,
          json: async () => ({
            success: true,
            worker_id: '101',
            worker_name_hi: 'रमेश कुमार',
            worker_name_en: 'Ramesh Kumar',
            punch_type: 'IN',
            time: '09:00',
            gps_available: false,
            distance_meters: -1,
            speech_hi: 'ok',
            speech_en: 'ok'
          })
        };
      }
      throw new Error('Unexpected URL: ' + sUrl);
    }
  });

  await harness.flushMicrotasks(12);

  // Camera denied surfaces error box + fallback CTA cleanly
  assert.equal(harness.els['face-scanner-error'].classList.contains('hidden'), false);
  assert.match(harness.els['face-error-msg'].textContent, /कैमरा अनुमति बंद/);

  // Switch to Name + PIN fallback
  harness.ctx.switchToManualMode();
  assert.equal(harness.els['face-scanner-panel'].classList.contains('hidden'), true);
  assert.equal(harness.els['manual-punch-panel'].classList.contains('hidden'), false);
  assert.equal(harness.els['btn-switch-to-face'].classList.contains('hidden'), false);

  // Select worker 102 (has_face: true, has_pin: false) -> warning shown, button disabled, guaranteed 401 blocked
  harness.ctx.selectWorker('102');
  assert.equal(harness.els['fallback-face-warning'].classList.contains('hidden'), false);
  assert.equal(harness.els['pin-box'].classList.contains('hidden'), true);
  assert.equal(harness.els['btn-dominant-punch'].disabled, true);

  await harness.ctx.submitPunch('IN');
  assert.equal(punchCalls, 0);
  assert.equal(harness.els['result-modal'].classList.contains('hidden'), false);
  harness.ctx.closeResultModal();

  // Select worker 101 (has_face: true, has_pin: true) -> PIN shown, warning hidden, allowed with PIN
  harness.ctx.selectWorker('101');
  assert.equal(harness.els['fallback-face-warning'].classList.contains('hidden'), true);
  assert.equal(harness.els['pin-box'].classList.contains('hidden'), false);
  assert.equal(harness.els['btn-dominant-punch'].disabled, false);

  harness.els['worker-pin-input'].value = '4321';
  await harness.ctx.submitPunch('IN');
  assert.equal(punchCalls, 1);

  // Clean up modal / countdown timers cleanly
  harness.ctx.closeResultModal();
  harness.ctx.stopFaceScanner();
});
