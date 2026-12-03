'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');

const voice = require(path.join(__dirname, 'static', 'worker_voice.js'));

function bootWorkerHtmlHarness(options = {}) {
  const html = fs.readFileSync(path.join(__dirname, 'static', 'worker.html'), 'utf8');
  const script = html.slice(html.lastIndexOf('<script>') + 8, html.lastIndexOf('</script>'));

  const makeEl = (id) => {
    const classes = new Set();
    const attrs = {};
    return {
      id,
      value: '',
      type: id === 'worker-pin-input' ? 'password' : 'text',
      textContent: '',
      innerHTML: '',
      disabled: false,
      style: {},
      children: [],
      dataset: {},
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
      appendChild: (ch) => { return ch; },
      querySelector: () => null,
      focus: () => {},
      scrollIntoView: () => {}
    };
  };

  const els = {};
  const getEl = (id) => (els[id] || (els[id] = makeEl(id)));

  const recInstances = [];
  class FakeSpeechRecognition {
    constructor() {
      this.lang = '';
      this.interimResults = false;
      this.continuous = false;
      this.maxAlternatives = 1;
      this.aborted = false;
      this.stopped = false;
      recInstances.push(this);
    }
    start() {}
    stop() { this.stopped = true; }
    abort() { this.aborted = true; }
  }

  const spoken = [];
  const speechSynthesis = {
    speaking: false,
    pending: false,
    paused: false,
    cancel: () => {},
    resume: () => {},
    getVoices: () => [],
    speak: (u) => { spoken.push(u.text); }
  };

  const workspacePayload = options.workspacePayload || {
    workspace: {
      company_id: 'TEST-1',
      company_name: 'Test Factory',
      voice_stt_enabled: false,
      geofence: { enabled: false, latitude: 28.5, longitude: 77.2, radius_meters: 150 },
      workers: [
        { worker_id: '101', name: 'Ramesh Kumar', hindi_name: 'रमेश कुमार', has_pin: false },
        { worker_id: '102', name: 'Suresh Verma', hindi_name: 'सुरेश वर्मा', has_pin: true }
      ]
    }
  };

  const fetchMock = options.fetch || (async (url) => {
    if (String(url).includes('/api/worker/workspace/')) {
      return { ok: true, status: 200, json: async () => workspacePayload };
    }
    return {
      ok: false,
      status: 401,
      json: async () => ({
        success: false,
        error: 'INVALID_PIN',
        speech_hi: 'गलत पिन दर्ज किया गया है। कृपया सही पिन डालें।',
        speech_en: 'Incorrect worker PIN. Please try again.'
      })
    };
  });

  const windowObj = {
    location: { search: '?code=TEST-1' },
    isSecureContext: true,
    SpeechRecognition: FakeSpeechRecognition,
    speechSynthesis,
    SpeechSynthesisUtterance: function (t) { this.text = t; },
    HaaziriVoice: voice,
    lucide: { createIcons: () => {} }
  };
  windowObj.window = windowObj;

  const ctx = {
    window: windowObj,
    document: {
      documentElement: { lang: 'hi' },
      getElementById: getEl,
      createElement: () => makeEl('dyn')
    },
    navigator: {},
    localStorage: { getItem: () => null, setItem: () => {} },
    fetch: fetchMock,
    FormData: class { constructor() { this.fields = {}; } append(k, v) { this.fields[k] = v; } },
    URLSearchParams,
    SpeechSynthesisUtterance: windowObj.SpeechSynthesisUtterance,
    lucide: windowObj.lucide,
    HaaziriVoice: voice,
    setInterval: () => 0,
    clearInterval: () => {},
    setTimeout,
    clearTimeout,
    console
  };
  vm.runInNewContext(script, ctx, { filename: 'worker.html' });
  return { ctx, els, recInstances, spoken };
}

const SAMPLE_WORKERS = [
  { worker_id: '101', name: 'Ramesh Kumar', hindi_name: 'रमेश कुमार', has_pin: false },
  { worker_id: '102', name: 'Suresh Verma', hindi_name: 'सुरेश वर्मा', has_pin: true },
  { worker_id: '103', name: 'Anita Devi', hindi_name: 'अनीता देवी', has_pin: false },
  { worker_id: 'EMP-104', name: 'Gyandeep Sharma', hindi_name: 'ज्ञानदीप शर्मा', has_pin: true },
  { worker_id: '105', name: 'Lakshman Singh', hindi_name: 'लक्ष्मण सिंह', has_pin: true },
  { worker_id: '106', name: 'Rakesh Yadav', hindi_name: 'राकेश यादव', has_pin: false },
  { worker_id: '107', name: 'Rajesh Yadav', hindi_name: 'राजेश यादव', has_pin: false },
  { worker_id: '108', name: 'Anil Sharma', hindi_name: 'अनिल शर्मा', has_pin: false },
  { worker_id: '109', name: 'Sunil Sharma', hindi_name: 'सुनील शर्मा', has_pin: false },
  { worker_id: '110', name: 'Amit Singh', hindi_name: 'अमित सिंह', has_pin: false },
  { worker_id: '111', name: 'Vikas Chauhan', hindi_name: 'विकास चौहान', has_pin: false },
  { worker_id: '112', name: 'Ravi Patel', hindi_name: 'रवि पटेल', has_pin: false },
  { worker_id: '113', name: 'Bhola Prasad', hindi_name: 'भोला प्रसाद', has_pin: false }
];

test('Devanagari conjuncts and Laxman phonetic normalization', () => {
  assert.equal(voice.devanagariToLatin('क्षमा'), 'kshama');
  assert.equal(voice.devanagariToLatin('ज्ञानदीप'), 'gyanadip');
  assert.equal(voice.devanagariToLatin('लक्ष्मण'), 'lakshman');
  assert.equal(voice.phoneticSkeleton('Laxman'), voice.phoneticSkeleton(voice.devanagariToLatin('लक्ष्मण')));
});

test('Voice search distinguishes Ramesh from Rakesh/Rajesh and avoids cross-name false positives', () => {
  const ramesh = voice.findBestWorkerMatches(SAMPLE_WORKERS, ['रमेश']);
  assert.equal(ramesh.matches[0].w.worker_id, '101');
  assert.equal(voice.isClearWinner(ramesh.matches), true);
  assert.ok(!ramesh.matches.some(m => m.w.worker_id === '106' || m.w.worker_id === '107'));

  const anil = voice.findBestWorkerMatches(SAMPLE_WORKERS, ['अनिल']);
  assert.equal(anil.matches[0].w.worker_id, '108');
  assert.equal(voice.isClearWinner(anil.matches), true);

  const sunil = voice.findBestWorkerMatches(SAMPLE_WORKERS, ['सुनील']);
  assert.equal(sunil.matches[0].w.worker_id, '109');
  assert.ok(!sunil.matches.some(m => m.w.worker_id === '110'));

  const vikasOnSubset = voice.findBestWorkerMatches(
    SAMPLE_WORKERS.filter(w => w.worker_id === '106'),
    ['विकास']
  );
  assert.equal(vikasOnSubset.matches.length, 0);

  const bikash = voice.findBestWorkerMatches(SAMPLE_WORKERS, ['बिकाश']);
  assert.equal(bikash.matches[0].w.worker_id, '111');
});

test('Voice search handles Hindi filler sentences, Laxman, and Ravi', () => {
  const polite = voice.findBestWorkerMatches(SAMPLE_WORKERS, ['मेरा नाम सुरेश वर्मा है']);
  assert.equal(polite.matches[0].w.worker_id, '102');
  assert.ok(polite.topScore >= 90);
  assert.equal(voice.isClearWinner(polite.matches), true);

  const speaking = voice.findBestWorkerMatches(SAMPLE_WORKERS, ['रमेश बोल रहा हूं']);
  assert.equal(speaking.matches[0].w.worker_id, '101');
  assert.ok(!speaking.matches.some(m => m.w.worker_id === '113'));

  const laxman = voice.findBestWorkerMatches(SAMPLE_WORKERS, ['Laxman']);
  assert.equal(laxman.matches[0].w.worker_id, '105');
  assert.equal(voice.isClearWinner(laxman.matches), true);

  const ravi = voice.findBestWorkerMatches(SAMPLE_WORKERS, ['रबि']);
  assert.equal(ravi.matches[0].w.worker_id, '112');
});

test('Voice search handles alphanumeric IDs and Devanagari English digit names', () => {
  const devEng = voice.findBestWorkerMatches(SAMPLE_WORKERS, ['वन जीरो वन']);
  assert.equal(devEng.matches[0].w.worker_id, '101');
  assert.equal(voice.isClearWinner(devEng.matches), true);

  const empSpace = voice.findBestWorkerMatches(SAMPLE_WORKERS, ['emp 104']);
  assert.equal(empSpace.matches[0].w.worker_id, 'EMP-104');
  assert.equal(voice.isClearWinner(empSpace.matches), true);

  const empHindiNum = voice.findBestWorkerMatches(SAMPLE_WORKERS, ['एक सौ चार']);
  assert.equal(empHindiNum.matches[0].w.worker_id, 'EMP-104');
  assert.equal(voice.isClearWinner(empHindiNum.matches), true);
});

test('Voice search never auto-selects low-confidence garbage and respects alternative rank', () => {
  const noise = voice.findBestWorkerMatches(SAMPLE_WORKERS, ['हाँ जी चाय']);
  assert.equal(voice.isClearWinner(noise.matches), false);

  const ranked = voice.findBestWorkerMatches(SAMPLE_WORKERS, ['रमेश', '102']);
  assert.equal(ranked.matches[0].w.worker_id, '101');
});

test('Spoken PIN parses Devanagari English digits, Romanized Hindi, thousands, and preserves 5-6 digits', () => {
  assert.equal(voice.parseSpokenPin(['वन टू थ्री फोर'], 6).digits, '1234');
  assert.equal(voice.parseSpokenPin(['फोर फाइव सिक्स सेवन'], 6).digits, '4567');
  assert.equal(voice.parseSpokenPin(['ek do teen char'], 6).digits, '1234');
  assert.equal(voice.parseSpokenPin(['two thousand five'], 6).digits, '2005');
  assert.equal(voice.parseSpokenPin(['एक हज़ार दो सौ चौंतीस'], 6).digits, '1234');
  assert.equal(voice.parseSpokenPin(['4 digits 1 2 3 4'], 6).digits, '1234');
  assert.equal(voice.parseSpokenPin(['4 अंकों का पिन 1 2 3 4'], 6).digits, '1234');
  assert.equal(voice.parseSpokenPin(['PIN for Ramesh is 1 2 3'], 6).digits, '123');
  assert.equal(voice.parseSpokenPin(['one to three for'], 6).digits, '1234');
  assert.equal(voice.parseSpokenPin(['छ 7 8 9'], 6).digits, '6789');
  assert.equal(voice.parseSpokenPin(['123456', '1234'], 6).digits, '123456');
  assert.equal(voice.parseSpokenPin(['डबल जीरो एक दो'], 6).digits, '0012');

  const tooLong = voice.parseSpokenPin(['एक दो तीन चार पांच छह सात आठ'], 6);
  assert.equal(tooLong.truncated, true);
  assert.equal(tooLong.rawLength, 8);
});

test('Visible selection helper prevents hidden worker punch hazards', () => {
  const visibleOnly = SAMPLE_WORKERS.slice(1, 3);
  assert.equal(voice.resolveVisibleSelection('101', visibleOnly, true), '');
  assert.equal(voice.resolveVisibleSelection('102', visibleOnly, true), '102');
  assert.equal(voice.resolveVisibleSelection('101', visibleOnly, false), '101');
});

test('worker.html speech lifecycle avoids stale-session clobber, clears invalid selection, and flags INVALID_PIN', async () => {
  const { ctx, els, recInstances, spoken } = bootWorkerHtmlHarness();
  await new Promise(r => setTimeout(r, 20));

  // 1. Stale session onend must not reset a newly restarted capture session
  ctx.startVoiceLookup();
  assert.equal(recInstances.length, 1);
  assert.equal(els['btn-voice-search'].classList.contains('listening'), true);

  ctx.stopSpeechCapture(true);
  ctx.startVoiceLookup();
  assert.equal(recInstances.length, 2);
  recInstances[0].onend();
  assert.equal(els['btn-voice-search'].classList.contains('listening'), true);
  assert.equal(els['btn-voice-search'].getAttribute('aria-pressed'), 'true');

  // 2. Empty voice match clears previously selected default worker to prevent wrong-person punch
  recInstances[1].onresult({ results: [[{ transcript: 'हाँ जी चाय' }]] });
  assert.equal(els['btn-voice-search'].classList.contains('listening'), false);
  assert.equal(els['voice-search-status'].getAttribute('data-state'), 'warn');

  // Calling submitPunch without a selected worker rejects instead of punching hidden default worker
  await ctx.submitPunch('IN');
  assert.equal(els['result-modal'].classList.contains('hidden'), false);
  assert.equal(els['modal-stamp-badge'].textContent, 'ERROR');

  // 3. Overlong spoken PIN (>6 digits) warns and refuses silent truncation
  ctx.selectWorker('102');
  ctx.applyVoicePinTranscripts(['12345678']);
  assert.equal(els['worker-pin-input'].value, '');
  assert.equal(els['pin-voice-status'].getAttribute('data-state'), 'warn');

  // 4. Valid spoken PIN then server INVALID_PIN updates pin-voice-status to error and preserves confirmation replay
  ctx.applyVoicePinTranscripts(['4321']);
  assert.equal(els['worker-pin-input'].value, '4321');
  assert.equal(els['pin-voice-status'].getAttribute('data-state'), 'ok');

  await ctx.submitPunch('IN');
  assert.equal(els['pin-voice-status'].getAttribute('data-state'), 'error');
  const countBeforeReplay = spoken.length;
  ctx.replayLastSpeech();
  assert.equal(spoken.length, countBeforeReplay + 1);
  assert.match(spoken[spoken.length - 1], /गलत पिन/);
});
