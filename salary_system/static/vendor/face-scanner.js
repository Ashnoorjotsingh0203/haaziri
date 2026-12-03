(function (root, factory) {
  const api = factory();
  if (typeof module !== 'undefined' && module.exports) {
    module.exports = api;
  }
  if (root) {
    root.HaaziriFace = api;
  }
})(typeof globalThis !== 'undefined' ? globalThis : this, function () {
  'use strict';

  const HUMAN_CDN_BASE = 'https://cdn.jsdelivr.net/npm/@vladmandic/human@3.3.6';
  const DEFAULT_BLINK_WINDOW_MS = 6000;
  const PRIMARY_MIN_BOX_SCORE = 0.75;
  const PRIMARY_MIN_BOX_RATIO = 0.22;
  const BYSTANDER_MIN_BOX_SCORE = 0.65;
  const BYSTANDER_MIN_BOX_RATIO = 0.14;
  const MIN_NORM_EPS = 1e-9;

  const HUMAN_CONFIG = {
    modelBasePath: HUMAN_CDN_BASE + '/models/',
    face: {
      enabled: true,
      detector: { rotation: true, maxDetected: 3 },
      mesh: { enabled: true },
      iris: { enabled: true },
      description: { enabled: true },
      emotion: { enabled: false }
    },
    body: { enabled: false },
    hand: { enabled: false },
    object: { enabled: false },
    segmentation: { enabled: false },
    gesture: { enabled: true }
  };

  let humanInstance = null;
  let humanLoadingPromise = null;

  /**
   * Lazily imports @vladmandic/human from CDN and returns a configured singleton instance.
   */
  async function createHumanInstance() {
    if (humanInstance) return humanInstance;
    if (humanLoadingPromise) return humanLoadingPromise;

    humanLoadingPromise = (async () => {
      try {
        const mod = await import(HUMAN_CDN_BASE + '/dist/human.esm.js');
        const HumanCtor = mod && (mod.default || mod.Human);
        if (typeof HumanCtor !== 'function') {
          throw new Error('Failed to load @vladmandic/human constructor');
        }
        const instance = new HumanCtor(HUMAN_CONFIG);
        if (typeof instance.load === 'function') {
          await instance.load();
        }
        humanInstance = instance;
        return humanInstance;
      } catch (err) {
        humanLoadingPromise = null;
        throw err;
      }
    })();

    return humanLoadingPromise;
  }

  function extractFaceBox(face, frameWidth, frameHeight) {
    if (!face || typeof face !== 'object') return null;
    if (Array.isArray(face.box) && face.box.length >= 4) {
      const box = [Number(face.box[0]), Number(face.box[1]), Number(face.box[2]), Number(face.box[3])];
      if (box.every(Number.isFinite) && box[2] > 0 && box[3] > 0) {
        return box;
      }
    }
    if (Array.isArray(face.boxRaw) && face.boxRaw.length >= 4 && frameWidth > 0 && frameHeight > 0) {
      const box = [
        Number(face.boxRaw[0]) * frameWidth,
        Number(face.boxRaw[1]) * frameHeight,
        Number(face.boxRaw[2]) * frameWidth,
        Number(face.boxRaw[3]) * frameHeight
      ];
      if (box.every(Number.isFinite) && box[2] > 0 && box[3] > 0) {
        return box;
      }
    }
    return null;
  }

  function getBoxScore(face) {
    return face && typeof face.boxScore === 'number' && Number.isFinite(face.boxScore)
      ? face.boxScore
      : 0;
  }

  /**
   * Evaluates a Human detection frame for face presence, quality thresholds, and multi-face crowding.
   */
  function evaluateFaceFrame(result, frameWidth, frameHeight) {
    const fw = Number(frameWidth);
    const fh = Number(frameHeight);
    const rawFaces = result && Array.isArray(result.face) ? result.face : [];
    const candidates = [];

    for (let i = 0; i < rawFaces.length; i++) {
      const face = rawFaces[i];
      const box = extractFaceBox(face, fw, fh);
      if (!box) continue;
      candidates.push({
        face,
        box,
        score: getBoxScore(face)
      });
    }

    if (candidates.length === 0) {
      return { status: 'no_face', face: null, boxRatio: 0 };
    }

    candidates.sort((a, b) => {
      const aCredible = a.score >= BYSTANDER_MIN_BOX_SCORE ? 1 : 0;
      const bCredible = b.score >= BYSTANDER_MIN_BOX_SCORE ? 1 : 0;
      if (aCredible !== bCredible) return bCredible - aCredible;
      if (b.box[2] !== a.box[2]) return b.box[2] - a.box[2];
      return b.score - a.score;
    });

    const primary = candidates[0];
    const hasValidWidth = Number.isFinite(fw) && fw > 0;
    const boxRatio = hasValidWidth ? primary.box[2] / fw : 0;

    if (hasValidWidth && candidates.length > 1) {
      for (let i = 1; i < candidates.length; i++) {
        const other = candidates[i];
        const otherRatio = other.box[2] / fw;
        if (other.score >= BYSTANDER_MIN_BOX_SCORE && otherRatio >= BYSTANDER_MIN_BOX_RATIO) {
          return {
            status: 'multiple_faces',
            face: primary.face,
            boxRatio
          };
        }
      }
    }

    if (primary.score < PRIMARY_MIN_BOX_SCORE || boxRatio < PRIMARY_MIN_BOX_RATIO) {
      return {
        status: 'poor_quality',
        face: primary.face,
        boxRatio
      };
    }

    return {
      status: 'ready',
      face: primary.face,
      boxRatio
    };
  }

  function pointDist(a, b) {
    if (!Array.isArray(a) || !Array.isArray(b) || a.length < 2 || b.length < 2) return 0;
    const dx = Number(a[0]) - Number(b[0]);
    const dy = Number(a[1]) - Number(b[1]);
    return Math.hypot(dx, dy);
  }

  function computeEyeAspectRatio(upper, lower) {
    if (!Array.isArray(upper) || !Array.isArray(lower) || upper.length < 5 || lower.length < 5) {
      return null;
    }
    const horiz = pointDist(upper[0], upper[upper.length - 1]);
    if (!Number.isFinite(horiz) || horiz <= 1) return null;
    const midIdx = Math.floor(upper.length / 2);
    const vert = pointDist(upper[midIdx], lower[Math.min(midIdx, lower.length - 1)]);
    return vert / horiz;
  }

  /**
   * Returns true when Human blink gestures or explicit closed-eye openness signals are present.
   */
  function hasEyeBlinkGesture(face, gestures) {
    const list = Array.isArray(gestures)
      ? gestures
      : (face && Array.isArray(face.gestures) ? face.gestures : []);

    for (let i = 0; i < list.length; i++) {
      const entry = list[i];
      const rawLabel = typeof entry === 'string'
        ? entry
        : (entry && typeof entry === 'object' ? (entry.gesture || entry.name || '') : '');
      const label = String(rawLabel).trim().toLowerCase();
      if (!label) continue;
      if (label === 'blink left eye' || label === 'blink right eye' || /\bblink\b/.test(label)) {
        return true;
      }
    }

    if (!face || typeof face !== 'object') return false;
    if (face.eyesClosed === true || face.isBlinking === true || face.blink === true) {
      return true;
    }
    if (typeof face.eyeOpenness === 'number' && Number.isFinite(face.eyeOpenness) && face.eyeOpenness < 0.22) {
      return true;
    }
    if (typeof face.leftEyeOpen === 'number' && Number.isFinite(face.leftEyeOpen) && face.leftEyeOpen < 0.22) {
      return true;
    }
    if (typeof face.rightEyeOpen === 'number' && Number.isFinite(face.rightEyeOpen) && face.rightEyeOpen < 0.22) {
      return true;
    }

    const ann = face.annotations;
    if (ann && typeof ann === 'object') {
      const leftEar = computeEyeAspectRatio(ann.leftEyeUpper0, ann.leftEyeLower0);
      const rightEar = computeEyeAspectRatio(ann.rightEyeUpper0, ann.rightEyeLower0);
      if ((leftEar !== null && leftEar < 0.12) || (rightEar !== null && rightEar < 0.12)) {
        return true;
      }
    }

    return false;
  }

  function cloneFiniteVector(vec) {
    if (!vec || typeof vec.length !== 'number' || vec.length === 0) return null;
    const out = new Array(vec.length);
    for (let i = 0; i < vec.length; i++) {
      const val = Number(vec[i]);
      if (!Number.isFinite(val)) return null;
      out[i] = val;
    }
    return out;
  }

  /**
   * Computes an L2-normalized element-wise mean embedding across aligned face frames.
   */
  function averageEmbeddings(vectors) {
    if (!Array.isArray(vectors) || vectors.length === 0) return [];
    let dim = 0;
    const valid = [];

    for (let i = 0; i < vectors.length; i++) {
      const cloned = cloneFiniteVector(vectors[i]);
      if (!cloned) continue;
      if (dim === 0) {
        dim = cloned.length;
      }
      if (cloned.length === dim) {
        valid.push(cloned);
      }
    }

    if (valid.length === 0 || dim === 0) return [];

    const mean = new Array(dim).fill(0);
    for (let i = 0; i < valid.length; i++) {
      const vec = valid[i];
      for (let j = 0; j < dim; j++) {
        mean[j] += vec[j];
      }
    }

    let sumSq = 0;
    for (let j = 0; j < dim; j++) {
      mean[j] /= valid.length;
      sumSq += mean[j] * mean[j];
    }

    const norm = Math.sqrt(sumSq);
    if (!Number.isFinite(norm) || norm <= MIN_NORM_EPS) return [];

    for (let j = 0; j < dim; j++) {
      mean[j] /= norm;
    }
    return mean;
  }

  /**
   * Tracks continuous open_eyes -> blinking -> open_eyes liveness transitions within a time window.
   */
  function createBlinkTracker(windowMs = DEFAULT_BLINK_WINDOW_MS) {
    const effectiveWindowMs = Number.isFinite(Number(windowMs)) && Number(windowMs) > 0
      ? Number(windowMs)
      : DEFAULT_BLINK_WINDOW_MS;

    let phase = 'searching';
    let firstOpenEmbedding = null;
    let lastOpenMs = null;
    let blinkStartMs = null;
    let verifiedEmbedding = null;

    function reset() {
      phase = 'searching';
      firstOpenEmbedding = null;
      lastOpenMs = null;
      blinkStartMs = null;
      verifiedEmbedding = null;
    }

    function step(evalResult, gestures, nowMs) {
      const ts = typeof nowMs === 'number' && Number.isFinite(nowMs) ? nowMs : Date.now();

      if (!evalResult || evalResult.status === 'no_face') {
        reset();
        return { state: 'searching', reason: 'no_face' };
      }

      if (evalResult.status === 'multiple_faces') {
        reset();
        return { state: 'warning', reason: 'multiple_faces' };
      }

      if (evalResult.status !== 'ready') {
        reset();
        return { state: 'warning', reason: evalResult.status || 'poor_quality' };
      }

      if (phase === 'verified' && verifiedEmbedding) {
        return { state: 'verified', embedding: verifiedEmbedding.slice() };
      }

      const face = evalResult.face;
      const isBlinking = hasEyeBlinkGesture(face, gestures);
      const emb = face ? cloneFiniteVector(face.embedding) : null;

      if (phase === 'searching') {
        if (isBlinking) {
          return { state: 'searching', reason: 'open_eyes_required' };
        }
        phase = 'wait_blink';
        lastOpenMs = ts;
        firstOpenEmbedding = emb;
        return { state: 'wait_blink' };
      }

      if (phase === 'wait_blink') {
        if (!isBlinking) {
          lastOpenMs = ts;
          if (emb) {
            firstOpenEmbedding = emb;
          }
          return { state: 'wait_blink' };
        }
        if (lastOpenMs !== null && (ts < lastOpenMs || (ts - lastOpenMs) > effectiveWindowMs)) {
          reset();
          return { state: 'searching', reason: 'blink_timeout' };
        }
        phase = 'blinking';
        blinkStartMs = ts;
        return { state: 'blinking' };
      }

      if (phase === 'blinking') {
        const clockBackwards = (blinkStartMs !== null && ts < blinkStartMs) || (lastOpenMs !== null && ts < lastOpenMs);
        const blinkExpired = blinkStartMs !== null && (ts - blinkStartMs) >= effectiveWindowMs;
        const windowExpired = lastOpenMs !== null && (ts - lastOpenMs) > effectiveWindowMs;
        if (clockBackwards || blinkExpired || windowExpired) {
          reset();
          return { state: 'searching', reason: 'blink_timeout' };
        }

        if (isBlinking) {
          return { state: 'blinking' };
        }

        const samples = [];
        if (firstOpenEmbedding) samples.push(firstOpenEmbedding);
        if (emb) samples.push(emb);

        if (samples.length === 0) {
          phase = 'wait_blink';
          lastOpenMs = ts;
          blinkStartMs = null;
          return { state: 'wait_blink', reason: 'embedding_pending' };
        }

        const averaged = averageEmbeddings(samples);
        if (averaged.length === 0) {
          reset();
          return { state: 'searching', reason: 'invalid_embedding' };
        }

        phase = 'verified';
        verifiedEmbedding = averaged;
        return { state: 'verified', embedding: verifiedEmbedding.slice() };
      }

      reset();
      return { state: 'searching' };
    }

    return { step, reset };
  }

  /**
   * Crops a padded square face thumbnail from a video, image, or canvas element as a JPEG data URL.
   */
  function cropFaceThumbDataURL(sourceEl, faceBox, size = 96, quality = 0.78) {
    if (typeof document === 'undefined' || !sourceEl || !Array.isArray(faceBox) || faceBox.length < 4) {
      return '';
    }
    const srcW = Number(sourceEl.videoWidth || sourceEl.naturalWidth || sourceEl.width || 0);
    const srcH = Number(sourceEl.videoHeight || sourceEl.naturalHeight || sourceEl.height || 0);
    if (!(srcW > 0 && srcH > 0)) return '';

    const bx = Number(faceBox[0]);
    const by = Number(faceBox[1]);
    const bw = Number(faceBox[2]);
    const bh = Number(faceBox[3]);
    if (![bx, by, bw, bh].every(Number.isFinite) || bw <= 0 || bh <= 0) return '';

    const targetSize = Number.isFinite(Number(size)) && Number(size) > 0 ? Math.round(Number(size)) : 96;
    const jpegQuality = Number.isFinite(Number(quality)) && Number(quality) > 0 && Number(quality) <= 1
      ? Number(quality)
      : 0.78;

    const cx = bx + bw / 2;
    const cy = by + bh / 2;
    const side = Math.min(Math.max(bw, bh) * 1.35, srcW, srcH);
    const sx = Math.max(0, Math.min(srcW - side, cx - side / 2));
    const sy = Math.max(0, Math.min(srcH - side, cy - side / 2));

    const canvas = document.createElement('canvas');
    canvas.width = targetSize;
    canvas.height = targetSize;
    const ctx = canvas.getContext && canvas.getContext('2d');
    if (!ctx) return '';

    ctx.drawImage(sourceEl, sx, sy, side, side, 0, 0, targetSize, targetSize);
    return canvas.toDataURL('image/jpeg', jpegQuality);
  }

  function resolveEnrolledFaceCount(arg) {
    if (typeof arg === 'number' && Number.isFinite(arg)) {
      return Math.max(0, arg);
    }
    if (arg && typeof arg === 'object') {
      const raw = arg.enrolledFaceCount !== undefined ? arg.enrolledFaceCount : arg.enrolled_face_count;
      const num = Number(raw);
      return Number.isFinite(num) ? Math.max(0, num) : 0;
    }
    return 0;
  }

  /**
   * Builds initial shared-phone scanner state based on workspace enrolled face count.
   */
  function buildInitialScannerState(enrolledFaceCount) {
    const count = resolveEnrolledFaceCount(enrolledFaceCount);
    return {
      mode: count > 0 ? 'face' : 'manual',
      enrolledFaceCount: count,
      selectedWorkerId: '',
      verifiedFaceEmbedding: null,
      pinValue: ''
    };
  }

  /**
   * Returns a clean reset state for the next worker on a shared gate phone.
   */
  function resetSharedPhoneState(state) {
    return buildInitialScannerState(state);
  }

  /**
   * Validates an owner face-enrollment draft before submitting to the server.
   */
  function validateEnrollmentDraft(opts) {
    const { hasExistingPin, backupPin, hasEmbedding } = opts && typeof opts === 'object' ? opts : {};
    if (!hasEmbedding) {
      return { ok: false, errorKey: 'NO_FACE_CAPTURED' };
    }
    const trimmedPin = typeof backupPin === 'string'
      ? backupPin.trim()
      : String(backupPin == null ? '' : backupPin).trim();
    if (trimmedPin !== '') {
      if (!/^[0-9]{4,6}$/.test(trimmedPin)) {
        return { ok: false, errorKey: 'INVALID_BACKUP_PIN' };
      }
      return { ok: true };
    }
    if (!hasExistingPin) {
      return { ok: false, errorKey: 'BACKUP_PIN_REQUIRED' };
    }
    return { ok: true };
  }

  /**
   * Returns true when the workspace has at least one enrolled worker face.
   */
  function shouldDefaultToFaceScanner(workspace) {
    if (!workspace || typeof workspace !== 'object') return false;
    const raw = workspace.enrolled_face_count ?? workspace.enrolledFaceCount ?? 0;
    const count = Number(raw);
    return Number.isFinite(count) && count > 0;
  }

  /**
   * Determines PIN and submission eligibility when a worker uses the manual Name + PIN fallback.
   */
  function resolveFallbackWorkerRule(worker) {
    const hasFace = Boolean(worker && (worker.has_face ?? worker.hasFace));
    const hasPin = Boolean(worker && (worker.has_pin ?? worker.hasPin));
    if (hasFace && hasPin) {
      return { allowSubmit: true, requirePin: true, blockReason: '' };
    }
    if (hasFace && !hasPin) {
      return { allowSubmit: false, requirePin: true, blockReason: 'FACE_OR_OWNER_PIN_REQUIRED' };
    }
    return { allowSubmit: true, requirePin: hasPin, blockReason: '' };
  }

  return {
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
  };
});
