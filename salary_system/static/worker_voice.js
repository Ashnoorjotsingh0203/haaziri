(function (root, factory) {
  const exportsObj = factory();
  if (typeof module === 'object' && module.exports) {
    module.exports = exportsObj;
  }
  if (root) {
    root.HaaziriVoice = exportsObj;
  }
})(typeof globalThis !== 'undefined' ? globalThis : this, function () {
  'use strict';

  const DEV_VOWELS = {
    'अ': 'a', 'आ': 'aa', 'इ': 'i', 'ई': 'i', 'उ': 'u', 'ऊ': 'u',
    'ऋ': 'ri', 'ए': 'e', 'ऐ': 'ai', 'ओ': 'o', 'औ': 'au', 'ऑ': 'o', 'ऍ': 'e'
  };

  const DEV_MATRAS = {
    'ा': 'a', 'ि': 'i', 'ी': 'i', 'ु': 'u', 'ू': 'u',
    'ृ': 'ri', 'े': 'e', 'ै': 'ai', 'ो': 'o', 'ौ': 'au', 'ॉ': 'o', 'ॅ': 'e'
  };

  const DEV_CONSONANTS = {
    'क': 'k', 'ख': 'kh', 'ग': 'g', 'घ': 'gh', 'ङ': 'n',
    'च': 'ch', 'छ': 'chh', 'ज': 'j', 'झ': 'jh', 'ञ': 'n',
    'ट': 't', 'ठ': 'th', 'ड': 'd', 'ढ': 'dh', 'ण': 'n',
    'त': 't', 'थ': 'th', 'द': 'd', 'ध': 'dh', 'न': 'n',
    'प': 'p', 'फ': 'ph', 'ब': 'b', 'भ': 'bh', 'म': 'm',
    'य': 'y', 'र': 'r', 'ल': 'l', 'व': 'v', 'श': 'sh',
    'ष': 'sh', 'स': 's', 'ह': 'h',
    'क़': 'k', 'ख़': 'kh', 'ग़': 'g', 'ज़': 'z', 'ड़': 'd', 'ढ़': 'dh', 'फ़': 'f', 'य़': 'y',
    '\u0958': 'k', '\u0959': 'kh', '\u095A': 'g', '\u095B': 'z', '\u095C': 'd', '\u095D': 'dh', '\u095E': 'f', '\u095F': 'y',
    'ळ': 'l', 'ऩ': 'n', 'ऱ': 'r'
  };

  const DEV_CONJUNCTS = {
    'क्ष': 'ksh',
    'ज्ञ': 'gy',
    'त्र': 'tr',
    'श्र': 'shr'
  };

  const DEV_DIGITS = {
    '०': '0', '१': '1', '२': '2', '३': '3', '४': '4',
    '५': '5', '६': '6', '७': '7', '८': '8', '९': '9'
  };

  const EN_BASE_NUMS = {
    zero: 0, oh: 0, o: 0,
    one: 1, two: 2, three: 3, four: 4, five: 5,
    six: 6, seven: 7, eight: 8, nine: 9, ten: 10,
    eleven: 11, twelve: 12, thirteen: 13, fourteen: 14, fifteen: 15,
    sixteen: 16, seventeen: 17, eighteen: 18, nineteen: 19,
    twenty: 20, thirty: 30, forty: 40, fourty: 40, fifty: 50,
    sixty: 60, seventy: 70, eighty: 80, ninety: 90
  };

  const EN_HOMOPHONE_NUMS = {
    won: 1, to: 2, too: 2, tree: 3, for: 4, fore: 4, ate: 8, niner: 9,
    shunya: 0, sunya: 0, sifar: 0,
    ek: 1, do: 2, doo: 2, teen: 3, tin: 3, char: 4, chaar: 4,
    paanch: 5, panch: 5, chhe: 6, chhah: 6, cheh: 6,
    saat: 7, sat: 7, aath: 8, ath: 8, nau: 9, no: 9, das: 10
  };

  const CONTEXT_SENSITIVE_NUM_WORDS = new Set(['for', 'to', 'too', 'won', 'ate', 'no', 'o', 'oh', 'ओ']);

  const HI_NUM_WORDS = {
    'शून्य': 0, 'सिफर': 0, 'सिफ़र': 0, 'जीरो': 0, 'ज़ीरो': 0, 'ज़ेरो': 0,
    'एक': 1, 'वन': 1,
    'दो': 2, 'टू': 2,
    'तीन': 3, 'थ्री': 3,
    'चार': 4, 'फोर': 4, 'फ़ोर': 4,
    'पांच': 5, 'पाँच': 5, 'फाइव': 5, 'फ़ाइव': 5, 'फाएव': 5,
    'छह': 6, 'छः': 6, 'छे': 6, 'छै': 6, 'छ': 6, 'सिक्स': 6,
    'सात': 7, 'सेवन': 7, 'सेवेन': 7,
    'आठ': 8, 'एट': 8, 'ऐट': 8,
    'नौ': 9, 'नाइन': 9, 'नाईन': 9,
    'दस': 10, 'टेन': 10,
    'ग्यारह': 11, 'बारह': 12, 'तेरह': 13, 'चौदह': 14, 'पंद्रह': 15, 'पन्द्रह': 15,
    'सोलह': 16, 'सत्रह': 17, 'अठारह': 18, 'उन्नीस': 19, 'बीस': 20,
    'इक्कीस': 21, 'बाईस': 22, 'तेईस': 23, 'चौबीस': 24, 'पच्चीस': 25, 'छब्बीस': 26, 'सत्ताईस': 27, 'सताईस': 27, 'अट्ठाईस': 28, 'उनतीस': 29, 'तीस': 30,
    'इकतीस': 31, 'बत्तीस': 32, 'तैंतीस': 33, 'चौंतीस': 34, 'पैंतीस': 35, 'छत्तीस': 36, 'सैंतीस': 37, 'अड़तीस': 38, 'अडतीस': 38, 'उनतालीस': 39, 'चालीस': 40,
    'इकतालीस': 41, 'बयालीस': 42, 'तैंतालीस': 43, 'चवालीस': 44, 'पैंतालीस': 45, 'छियालीस': 46, 'सैंतालीस': 47, 'अड़तालीस': 48, 'अडतालीस': 48, 'उनचास': 49, 'पचास': 50,
    'इक्यावन': 51, 'बावन': 52, 'तिरपन': 53, 'चौवन': 54, 'पचपन': 55, 'छप्पन': 56, 'सत्तावन': 57, 'अट्ठावन': 58, 'अठावन': 58, 'उनसठ': 59, 'साठ': 60,
    'इकसठ': 61, 'बासठ': 62, 'तिरसठ': 63, 'चौंसठ': 64, 'पैंसठ': 65, 'छियासठ': 66, 'सड़सठ': 67, 'सडसठ': 67, 'सरसठ': 67, 'अड़सठ': 68, 'अडसठ': 68, 'अरसठ': 68, 'उनहत्तर': 69, 'सत्तर': 70,
    'इकहत्तर': 71, 'बहत्तर': 72, 'तिहत्तर': 73, 'चौहत्तर': 74, 'पचहत्तर': 75, 'छिहत्तर': 76, 'सतहत्तर': 77, 'अठहत्तर': 78, 'अठत्तर': 78, 'उनासी': 79, 'अस्सी': 80,
    'इक्यासी': 81, 'बयासी': 82, 'तिरासी': 83, 'चौरासी': 84, 'पचासी': 85, 'छियासी': 86, 'सत्तासी': 87, 'अठासी': 88, 'अट्ठासी': 88, 'नवासी': 89, 'नबासी': 89, 'नब्बे': 90,
    'इक्यानवे': 91, 'बानवे': 92, 'तिरानवे': 93, 'चौरानवे': 94, 'पचानवे': 95, 'छियानवे': 96, 'सत्तानवे': 97, 'अट्ठानवे': 98, 'अठानवे': 98, 'अट्ठानबे': 98, 'निन्यानवे': 99, 'निन्यानबे': 99
  };

  const VOICE_STOP_WORDS = new Set([
    'id', 'no', 'number', 'name', 'is', 'my', 'find', 'search', 'select', 'worker', 'employee', 'pin', 'code', 'enter', 'the', 'please', 'ji',
    'for', 'of', 'a', 'an', 'sir', 'bhai', 'tap', 'punch', 'attendance', 'show', 'me', 'i', 'am', 'im', 'this',
    'आईडी', 'नंबर', 'नाम', 'मेरा', 'मेरी', 'मेरे', 'मैं', 'है', 'हैं', 'हूँ', 'हूं', 'रहा', 'रही', 'बोल',
    'खोजें', 'खोजो', 'चुनें', 'चुनो', 'लगाओ', 'लगाएं', 'हाज़िरी', 'हाजिरी', 'का', 'की', 'के', 'को', 'से',
    'पिन', 'कोड', 'डालें', 'कृपया', 'जी', 'भाई', 'सर', 'साहब', 'अपना', 'अपनी', 'दें', 'करें'
  ]);

  const LATIN_STOP_WORDS = new Set([
    'mera', 'meri', 'mere', 'mai', 'main', 'nam', 'naam', 'hai', 'hain', 'hoon', 'hun',
    'raha', 'rahi', 'bol', 'khojen', 'khojo', 'chunen', 'chuno', 'lagao', 'lagaen',
    'haaziri', 'haziri', 'ka', 'ki', 'ke', 'ko', 'se', 'kripaya', 'kripya',
    'sahab', 'apna', 'apni', 'aapka', 'den', 'karen'
  ]);

  const MULTIPLIER_WORDS = new Set(['double', 'triple', 'डबल', 'ट्रिपल']);
  const SCALE_WORDS = new Set(['hundred', 'सौ', 'thousand', 'हजार', 'हज़ार']);
  const CONNECTOR_WORDS = new Set(['and', 'और']);

  function replaceDevanagariDigits(str) {
    return String(str || '').replace(/[०-९]/g, ch => DEV_DIGITS[ch] || ch);
  }

  function normalizeCNCVariants(str) {
    return String(str || '')
      .replace(/सी\s*एन\s*सी/g, ' cnc ')
      .replace(/c\s*(?:and|&|n)\s*c/gi, ' cnc ');
  }

  function devanagariToLatin(input) {
    const text = normalizeCNCVariants(replaceDevanagariDigits(input));
    let out = '';
    let wordBuf = '';
    let pendingSchwa = false;

    const flushWord = () => {
      if (pendingSchwa && wordBuf.length > 1) {
        pendingSchwa = false;
      } else if (pendingSchwa) {
        wordBuf += 'a';
        pendingSchwa = false;
      }
      out += wordBuf;
      wordBuf = '';
    };

    const chars = Array.from(text);
    for (let i = 0; i < chars.length; i++) {
      const ch = chars[i];
      const next = chars[i + 1] || '';
      const pair = ch + next;
      const tri = pair + (chars[i + 2] || '');

      if (DEV_CONJUNCTS[tri]) {
        if (pendingSchwa) { wordBuf += 'a'; pendingSchwa = false; }
        wordBuf += DEV_CONJUNCTS[tri];
        pendingSchwa = true;
        i += 2;
        continue;
      }

      if (DEV_CONSONANTS[pair]) {
        if (pendingSchwa) { wordBuf += 'a'; pendingSchwa = false; }
        wordBuf += DEV_CONSONANTS[pair];
        pendingSchwa = true;
        i++;
        continue;
      }

      if (DEV_CONSONANTS[ch]) {
        if (pendingSchwa) { wordBuf += 'a'; pendingSchwa = false; }
        wordBuf += DEV_CONSONANTS[ch];
        pendingSchwa = true;
        continue;
      }

      if (ch === '्') {
        pendingSchwa = false;
        continue;
      }
      if (DEV_MATRAS[ch] !== undefined) {
        pendingSchwa = false;
        wordBuf += DEV_MATRAS[ch];
        continue;
      }
      if (DEV_VOWELS[ch] !== undefined) {
        if (pendingSchwa) { wordBuf += 'a'; pendingSchwa = false; }
        wordBuf += DEV_VOWELS[ch];
        continue;
      }
      if (ch === 'ं' || ch === 'ँ') {
        if (pendingSchwa) { wordBuf += 'a'; pendingSchwa = false; }
        wordBuf += 'n';
        continue;
      }
      if (ch === 'ः') {
        if (pendingSchwa) { wordBuf += 'a'; pendingSchwa = false; }
        wordBuf += 'h';
        continue;
      }
      if (ch === '़') {
        continue;
      }

      if (/[\s.,!?;:\-/'"()]+/.test(ch)) {
        flushWord();
        out += ch;
      } else {
        if (pendingSchwa) { wordBuf += 'a'; pendingSchwa = false; }
        wordBuf += ch;
      }
    }
    flushWord();
    return out.replace(/\s+/g, ' ').trim();
  }

  function normalizeSearchText(str) {
    return normalizeCNCVariants(replaceDevanagariDigits(String(str || '').toLowerCase()))
      .replace(/[.,!?;:'"()[\]{}]+/g, ' ')
      .replace(/[-_/]+/g, ' ')
      .replace(/\s+/g, ' ')
      .trim();
  }

  function isStopWord(tok) {
    return VOICE_STOP_WORDS.has(tok) || LATIN_STOP_WORDS.has(tok);
  }

  function stripStopWords(str) {
    const cleaned = normalizeSearchText(str);
    if (!cleaned) return '';
    const words = cleaned.split(' ').filter(t => t && !isStopWord(t));
    return words.length ? words.join(' ') : cleaned;
  }

  function cleanVoiceSearchQuery(rawText) {
    return stripStopWords(rawText);
  }

  function phoneticSkeleton(latinWord) {
    let s = String(latinWord || '').toLowerCase().replace(/[^a-z0-9]/g, '');
    if (!s) return '';
    if (/^\d+$/.test(s)) return s;
    const leadVowel = /^[aeiouy]/.test(s) ? s[0] : '';
    s = s
      .replace(/x/g, 'ks')
      .replace(/ph/g, 'f')
      .replace(/bh/g, 'b')
      .replace(/gh/g, 'g')
      .replace(/jh/g, 'j')
      .replace(/kh/g, 'k')
      .replace(/th/g, 't')
      .replace(/dh/g, 'd')
      .replace(/sh/g, 's')
      .replace(/chh/g, 'ch')
      .replace(/q/g, 'k')
      .replace(/w/g, 'v')
      .replace(/z/g, 'j')
      .replace(/c(?=[eiy])/g, 's')
      .replace(/c(?!h)/g, 'k')
      .replace(/([a-z])\1+/g, '$1');
    const consonants = s.replace(/[aeiouy]/g, '');
    if (!consonants) return s;
    return leadVowel ? (leadVowel + consonants) : consonants;
  }

  function labialNorm(skel) {
    return String(skel || '').replace(/b/g, 'v');
  }

  function editDistance(a, b) {
    const m = a.length;
    const n = b.length;
    if (m === 0) return n;
    if (n === 0) return m;
    const prev = new Array(n + 1);
    const curr = new Array(n + 1);
    for (let j = 0; j <= n; j++) prev[j] = j;
    for (let i = 1; i <= m; i++) {
      curr[0] = i;
      for (let j = 1; j <= n; j++) {
        const cost = a[i - 1] === b[j - 1] ? 0 : 1;
        curr[j] = Math.min(prev[j] + 1, curr[j - 1] + 1, prev[j - 1] + cost);
      }
      for (let j = 0; j <= n; j++) prev[j] = curr[j];
    }
    return prev[n];
  }

  function isLiteralNumericToken(tok) {
    if (!tok) return false;
    return /^\d+$/.test(tok) ||
      HI_NUM_WORDS[tok] !== undefined ||
      EN_BASE_NUMS[tok] !== undefined ||
      MULTIPLIER_WORDS.has(tok) ||
      SCALE_WORDS.has(tok);
  }

  function extractNumericCandidates(rawText, allowHomophones) {
    const cleaned = normalizeSearchText(rawText);
    if (!cleaned) return '';
    const tokens = cleaned.split(' ').filter(Boolean);
    const pieces = [];
    let i = 0;

    const lookupSingleVal = (tok, idx) => {
      if (!tok) return null;
      if (/^\d+$/.test(tok)) return tok;
      if (HI_NUM_WORDS[tok] !== undefined) return String(HI_NUM_WORDS[tok]);
      if (EN_BASE_NUMS[tok] !== undefined && !CONTEXT_SENSITIVE_NUM_WORDS.has(tok)) {
        return String(EN_BASE_NUMS[tok]);
      }
      if (!allowHomophones) return null;

      if (tok === 'ओ') {
        const prev = tokens[idx - 1] || '';
        const next = tokens[idx + 1] || '';
        return (isLiteralNumericToken(prev) || isLiteralNumericToken(next)) ? '0' : null;
      }
      if (CONTEXT_SENSITIVE_NUM_WORDS.has(tok)) {
        const prev = tokens[idx - 1] || '';
        const next = tokens[idx + 1] || '';
        const prevNum = isLiteralNumericToken(prev) || EN_HOMOPHONE_NUMS[prev] !== undefined;
        const nextNum = isLiteralNumericToken(next) || EN_HOMOPHONE_NUMS[next] !== undefined;
        if (!prevNum && !nextNum) return null;
        if (next && !nextNum && !CONNECTOR_WORDS.has(next)) return null;
      }
      if (EN_BASE_NUMS[tok] !== undefined) return String(EN_BASE_NUMS[tok]);
      if (EN_HOMOPHONE_NUMS[tok] !== undefined) return String(EN_HOMOPHONE_NUMS[tok]);
      return null;
    };

    const readUpTo99 = (idx) => {
      if (idx >= tokens.length) return null;
      const t = tokens[idx];
      const v = lookupSingleVal(t, idx);
      if (v === null) return null;
      const n = Number(v);
      if (n >= 100) return null;
      if (EN_BASE_NUMS[t] !== undefined && n >= 20 && n <= 90 && n % 10 === 0 && idx + 1 < tokens.length) {
        const nextV = lookupSingleVal(tokens[idx + 1], idx + 1);
        if (nextV !== null && Number(nextV) >= 1 && Number(nextV) <= 9) {
          return { value: n + Number(nextV), text: String(n + Number(nextV)), consumed: 2 };
        }
      }
      return { value: n, text: v, consumed: 1 };
    };

    const readUpTo999 = (idx) => {
      if (idx >= tokens.length) return null;
      const head = lookupSingleVal(tokens[idx], idx);
      if (head === null) return null;
      const num = Number(head);
      if (num >= 1 && num <= 99 && (tokens[idx + 1] === 'hundred' || tokens[idx + 1] === 'सौ')) {
        let cursor = idx + 2;
        if (CONNECTOR_WORDS.has(tokens[cursor])) cursor++;
        const tail = readUpTo99(cursor);
        if (tail !== null) {
          return { value: num * 100 + tail.value, text: String(num * 100 + tail.value), consumed: (cursor + tail.consumed) - idx };
        }
        return { value: num * 100, text: String(num * 100), consumed: 2 };
      }
      return readUpTo99(idx);
    };

    while (i < tokens.length) {
      const tok = tokens[i];
      if (MULTIPLIER_WORDS.has(tok)) {
        const repeat = (tok === 'triple' || tok === 'ट्रिपल') ? 3 : 2;
        const nextVal = lookupSingleVal(tokens[i + 1], i + 1);
        if (nextVal !== null && nextVal.length === 1) {
          pieces.push(nextVal.repeat(repeat));
          i += 2;
          continue;
        }
      }

      const val = lookupSingleVal(tok, i);
      if (val !== null) {
        const num = Number(val);
        const nextTok = tokens[i + 1];
        if ((nextTok === 'thousand' || nextTok === 'हजार' || nextTok === 'हज़ार') && num >= 1 && num <= 99) {
          let cursor = i + 2;
          if (CONNECTOR_WORDS.has(tokens[cursor])) cursor++;
          const tail = readUpTo999(cursor);
          if (tail !== null) {
            pieces.push(String(num * 1000 + tail.value));
            i = cursor + tail.consumed;
            continue;
          }
          pieces.push(String(num * 1000));
          i += 2;
          continue;
        }

        const sub999 = readUpTo999(i);
        if (sub999 !== null && sub999.consumed > 1) {
          pieces.push(sub999.text);
          i += sub999.consumed;
          continue;
        }
        pieces.push(val);
      }
      i++;
    }
    return pieces.join('');
  }

  function stripPinLeadIn(raw) {
    let text = replaceDevanagariDigits(String(raw || '').trim());
    const prefixPatterns = [
      /^(?:my\s+pin\s+(?:number\s+is|is)?|enter\s+(?:the\s+)?pin|set\s+(?:my\s+)?pin\s+to|pin\s+(?:code\s+is|number\s+is|for\s+[\w\u0900-\u097F]+\s+is|is|number|code)?)\s+/i,
      /^(?:\d+|one|two|three|four|five|six|एक|दो|तीन|चार|पांच|पाँच|छह)\s*(?:digits?(?:\s+pin)?|अंकों?\s*(?:का|की)?\s*(?:पिन)?)\s+/i,
      /^(?:मेरा\s+पिन(?:\s+नंबर)?(?:\s+है)?|पिन(?:\s+कोड|\s+नंबर|\s+डालें)?(?:\s+है)?)\s+/i
    ];
    let changed = true;
    while (changed) {
      changed = false;
      for (const re of prefixPatterns) {
        const next = text.replace(re, '').trim();
        if (next !== text) {
          text = next;
          changed = true;
        }
      }
    }
    return text.replace(/\s+(?:hai|है|please|कृपया|ji|जी|digits?|अंक)\s*$/i, '').trim();
  }

  function parseSpokenPin(transcripts, maxLen) {
    const limit = Number.isFinite(maxLen) && maxLen > 0 ? maxLen : 6;
    const list = Array.isArray(transcripts) ? transcripts : [transcripts];
    let best = { digits: '', rawLength: 0, truncated: false, score: -1, bestTranscript: '' };

    list.forEach((rawItem, altIdx) => {
      const raw = String(rawItem || '').trim();
      if (!raw) return;
      const normalized = stripPinLeadIn(raw);
      if (!normalized) return;

      const rawDigitsOnly = normalized.replace(/\D+/g, '');
      const strictParsed = extractNumericCandidates(normalized, false);
      const looseParsed = extractNumericCandidates(normalized, true);

      const candidates = [];
      if (rawDigitsOnly) {
        candidates.push({ digits: rawDigitsOnly, bonus: 15 });
      }
      if (strictParsed && strictParsed !== rawDigitsOnly) {
        candidates.push({ digits: strictParsed, bonus: 12 });
      }
      if (looseParsed && looseParsed !== strictParsed && looseParsed !== rawDigitsOnly) {
        candidates.push({ digits: looseParsed, bonus: 2 });
      }

      const altBonus = Math.max(0, 4 - altIdx);
      for (const cand of candidates) {
        const rawLen = cand.digits.length;
        if (!rawLen) continue;
        const d = cand.digits.slice(0, limit);
        const truncated = rawLen > limit;
        let score = cand.bonus + altBonus;
        if (rawLen >= 4 && rawLen <= limit) {
          score += 50;
        } else if (truncated) {
          score += 30;
        } else {
          score += rawLen * 5;
        }
        if (score > best.score) {
          best = {
            digits: d,
            rawLength: rawLen,
            truncated,
            score,
            bestTranscript: raw
          };
        }
      }
    });
    return best;
  }

  function tokensMatchScore(qTok, wTok) {
    if (!qTok || !wTok) return 0;
    if (qTok === wTok) return 36;
    if (qTok.length >= 2 && wTok.startsWith(qTok)) return 28;
    if (wTok.length >= 3 && qTok.startsWith(wTok)) return 24;

    const qSkel = phoneticSkeleton(qTok);
    const wSkel = phoneticSkeleton(wTok);
    if (qSkel && wSkel && qSkel.length >= 2 && wSkel.length >= 2) {
      if (qSkel === wSkel) return 25;
      if (labialNorm(qSkel) === labialNorm(wSkel)) return 22;
      if (Math.min(qSkel.length, wSkel.length) >= 4 && qSkel[0] === wSkel[0] && editDistance(qSkel, wSkel) <= 1) {
        return 16;
      }
    }
    if (Math.min(qTok.length, wTok.length) >= 5 && qTok[0] === wTok[0] && editDistance(qTok, wTok) <= 1) {
      return 16;
    }
    return 0;
  }

  function escapeRegex(str) {
    return str.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  }

  function scoreWorkerMatch(w, rawQuery) {
    if (!w) return 0;
    const qNorm = normalizeSearchText(rawQuery);
    if (!qNorm) return 0;

    const qCore = stripStopWords(qNorm);
    const qLatin = normalizeSearchText(devanagariToLatin(qCore));
    const qCompact = qCore.replace(/\s+/g, '');

    const wId = String(w.worker_id || '').trim();
    const wIdNorm = normalizeSearchText(wId);
    const wIdCompact = wIdNorm.replace(/\s+/g, '');
    const wIdDigits = wIdNorm.replace(/\D+/g, '');

    const wNameNorm = normalizeSearchText(w.name);
    const wHindiNorm = normalizeSearchText(w.hindi_name);
    const wLatinFromHindi = normalizeSearchText(devanagariToLatin(w.hindi_name || ''));
    const wLatinCombined = [wNameNorm, wHindiNorm, wLatinFromHindi].filter(Boolean);

    const qDigits = extractNumericCandidates(qCore, false) || qCore.replace(/\D+/g, '');
    const hasIdKeyword = /\b(id|no|number)\b|आईडी|नंबर/.test(qNorm);
    const nonNumTokens = qCore.split(' ').filter(t =>
      t && !isStopWord(t) && !/^\d+$/.test(t) &&
      EN_BASE_NUMS[t] === undefined && HI_NUM_WORDS[t] === undefined &&
      !SCALE_WORDS.has(t) && !CONNECTOR_WORDS.has(t)
    );

    if (wIdNorm) {
      const allowDigitIdMatch = Boolean(qDigits) && (qDigits.length >= 2 || hasIdKeyword || nonNumTokens.length === 0);
      if (qCore === wIdNorm || (qCompact && qCompact === wIdCompact) || (allowDigitIdMatch && qDigits === wIdNorm)) {
        return 100;
      }
      if (allowDigitIdMatch && wIdDigits && qDigits.length >= 2 && qDigits === wIdDigits) {
        return 95;
      }
      if (qDigits && qDigits.length >= 2 && (wIdNorm.startsWith(qDigits) || wIdCompact.startsWith(qDigits))) {
        return 74;
      }
      if (qCompact && (qCompact.length >= 2 || !/\s/.test(qNorm)) && wIdCompact.includes(qCompact)) {
        return 64;
      }
    }

    for (const target of wLatinCombined) {
      if (!target) continue;
      if (qCore === target || (qLatin && qLatin === target)) return 98;
    }

    for (const target of wLatinCombined) {
      if (!target) continue;
      const matchesRaw = target.includes(qCore);
      const matchesLatin = Boolean(qLatin && qLatin.length >= 2 && target.includes(qLatin));
      if (!matchesRaw && !matchesLatin) continue;

      if (qCore.length === 1 && !/^\d$/.test(qCore) && !qLatin) {
        return target.startsWith(qCore) ? 70 : 62;
      }
      if (target.startsWith(qCore) || (qLatin && target.startsWith(qLatin))) {
        return 90;
      }
      const probe = matchesLatin ? qLatin : qCore;
      const wordBound = new RegExp('(?:^|\\s)' + escapeRegex(probe) + '(?:\\s|$)');
      if (wordBound.test(target)) {
        return 86;
      }
      return 74;
    }

    const filterTokens = (str) => String(str || '').split(' ').filter(t => t && !isStopWord(t));
    const qTokensLatin = filterTokens(qLatin);
    const qTokensRaw = filterTokens(qCore);
    const qTokens = qTokensLatin.length ? qTokensLatin : qTokensRaw;
    if (!qTokens.length) return 0;

    const wTokens = Array.from(new Set(wLatinCombined.join(' ').split(' ').filter(Boolean)));
    if (!wTokens.length) return 0;

    let matchedCount = 0;
    let tokenQualitySum = 0;
    for (const qt of qTokens) {
      let bestTokScore = 0;
      for (const wt of wTokens) {
        const s = tokensMatchScore(qt, wt);
        if (s > bestTokScore) bestTokScore = s;
      }
      if (bestTokScore > 0) {
        matchedCount++;
        tokenQualitySum += bestTokScore;
      }
    }

    if (matchedCount === 0) return 0;
    const avgTok = tokenQualitySum / qTokens.length;
    if (matchedCount === qTokens.length) {
      const coverageBonus = Math.round((matchedCount / wTokens.length) * 14);
      if (avgTok >= 28) {
        return Math.min(96, Math.round(72 + (avgTok / 36) * 14 + coverageBonus));
      }
      if (avgTok >= 22) {
        return Math.min(92, Math.round(68 + (avgTok / 36) * 12 + coverageBonus));
      }
      return Math.min(68, Math.round(50 + (avgTok / 36) * 12 + Math.round(coverageBonus * 0.5)));
    }
    return Math.round((matchedCount / qTokens.length) * (22 + avgTok * 0.65));
  }

  function rankWorkers(workerList, rawQuery) {
    const list = Array.isArray(workerList) ? workerList : [];
    const scored = list
      .map((w, idx) => ({ w, idx, score: scoreWorkerMatch(w, rawQuery) }))
      .filter(item => item.score > 0)
      .sort((a, b) => (b.score - a.score) || (a.idx - b.idx));
    const hasStrong = scored.length > 0 && scored[0].score >= 72;
    return hasStrong ? scored.filter(item => item.score >= 60) : scored;
  }

  function isClearWinner(matches) {
    if (!Array.isArray(matches) || !matches.length) return false;
    const top = matches[0];
    const second = matches[1];
    if (top.score >= 98) return true;
    if (top.score < 76) return false;
    if (!second) return true;
    return (top.score - second.score) >= 16;
  }

  function findBestWorkerMatches(workerList, transcripts) {
    const list = Array.isArray(transcripts) ? transcripts : [transcripts];
    let bestResult = { matches: [], bestTranscript: '', topScore: 0, effectiveScore: -1, isClear: false };

    list.forEach((rawItem, altIdx) => {
      const t = String(rawItem || '').trim();
      if (!t) return;
      const matches = rankWorkers(workerList, t);
      if (!matches.length) return;
      const topScore = matches[0].score;
      const clear = isClearWinner(matches);
      const rankBonus = Math.max(0, 6 - altIdx * 2);
      const effectiveScore = topScore + rankBonus;

      if (bestResult.isClear && bestResult.matches[0].w.worker_id !== matches[0].w.worker_id) {
        return;
      }
      if (effectiveScore > bestResult.effectiveScore || (!bestResult.isClear && clear)) {
        bestResult = {
          matches,
          bestTranscript: t,
          topScore,
          effectiveScore,
          isClear: clear
        };
      }
    });
    return {
      matches: bestResult.matches,
      bestTranscript: bestResult.bestTranscript,
      topScore: bestResult.topScore
    };
  }

  function resolveVisibleSelection(selectedId, visibleWorkers, hasActiveFilter) {
    if (!selectedId) return '';
    if (!hasActiveFilter) return selectedId;
    const visible = Array.isArray(visibleWorkers) && visibleWorkers.some(w => w.worker_id === selectedId);
    return visible ? selectedId : '';
  }

  return {
    replaceDevanagariDigits,
    devanagariToLatin,
    normalizeSearchText,
    cleanVoiceSearchQuery,
    phoneticSkeleton,
    editDistance,
    extractNumericCandidates,
    parseSpokenPin,
    tokensMatchScore,
    scoreWorkerMatch,
    rankWorkers,
    isClearWinner,
    findBestWorkerMatches,
    resolveVisibleSelection
  };
});
