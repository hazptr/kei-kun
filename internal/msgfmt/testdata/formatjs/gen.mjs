// Generates corpus.json, the FormatJS oracle for msgfmt's TestFormatJSCorpus: patterns, each
// either rejected by FormatJS or rendered by it in some locales with some arguments.
//
//     npm install --prefix <dir> intl-messageformat@12.2.1
//     node gen.mjs <dir> > corpus.json
//
// Deterministic: a fixed seed, so a rerun with the same FormatJS gives the same file.

import { createRequire } from 'node:module';
import path from 'node:path';

const dir = process.argv[2];
if (!dir) {
    throw new Error('usage: node gen.mjs <dir with node_modules/intl-messageformat>');
}
const require = createRequire(path.join(path.resolve(dir), 'gen.cjs'));
const { IntlMessageFormat } = require('intl-messageformat');
const { parse, TYPE } = require('@formatjs/icu-messageformat-parser');

// mulberry32: a small seeded PRNG.
let seed = 0x6b65696b;
function random() {
    seed = (seed + 0x6d2b79f5) | 0;
    let t = Math.imul(seed ^ (seed >>> 15), 1 | seed);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
}
const pick = (list) => list[Math.floor(random() * list.length)];

const options = { ignoreTag: true };

// Hand-written patterns, rendered in every locale below with every number below. Numbers stay
// under 1000 and locales avoid digit and grouping differences between x/text's CLDR 32 and Node's.
const templates = [
    'Not staff.',
    "don't",
    "it''s {x}",
    "'{x}'",
    "'{'{x}'}'",
    "'<t:1:R>' <t:{x}:R> <@1> <#2> <b>bold</b>",
    'a } b',
    '{n}',
    '{n, number}',
    '{n, number} MB',
    'Duplicate spam: {n, plural, one {# copy} other {# copies}}',
    '{n, plural, =0 {none} =1 {just one} one {# one} other {# more}}',
    '{n, plural, zero {z #} one {o #} two {t #} few {f #} many {m #} other {x #}}',
    "{n, plural, other {'#' # '{'#'}' it's}}",
    "{n, plural, other {#'#}}",
    '{n, plural, =-1 {minus} other {#}}',
    '{k, select, a {A {n, plural, one {# one} other {# more}}} b {B} other {O #}}',
    '{n, plural, other {{k, select, other {#}}}}',
    '{n, plural, one {{n, plural, other {inner #}}} other {outer #}}',
    '{ n , plural ,\n\t=0 {a}\r\n one {b}\n other {c}\n}',
    '{k, select, a {x} a_b {y} 1 {z} other {w}}',
    'Case {x}: {k, select, a {banned} b {kicked} other {action}}',
];
const locales = ['en', 'de', 'fr', 'pl', 'ru', 'ja', 'pt', 'cs', 'lt'];
const numbers = [0, 1, 2, 3, 5, 11, 12, 22, 101, 1.5, 2.25, -1];
const keys = ['a', 'b', 'a_b', '1', 'other', 'zz'];

// Pieces for random patterns, valid and broken.
const soup = [
    '{',
    '}',
    "'",
    "''",
    '#',
    '<',
    '>',
    ',',
    ' ',
    '\n',
    '\t',
    '\r',
    'n',
    'k',
    'x',
    'plural',
    'select',
    'number',
    'one',
    'other',
    'few',
    'zero',
    '=0',
    '=1',
    '=+1',
    '=01',
    '=-0',
    '=-1',
    'a',
    'b',
    'hi',
    "don't",
    '<t:1:R>',
    '{n}',
    '{n, number}',
    '{n, plural, one {# a} other {# b}}',
    '{k, select, a {A} other {O}}',
    'offset:1',
    'é',
    '-',
    '_',
    '.',
    'selectordinal',
    'date',
    '{k}',
    ' {',
    '} ',
    '{x, select, other {',
    '{n, plural, other {',
    '}}',
];

function space() {
    return pick(['', '', ' ', ' ', '  ', '\n', '\t', ' \r\n ']);
}

function text(inPlural) {
    const pieces = ['a', 'b c', "don't", "''", "'{'", "'}'", "'{}'", '<b>', '<t:1:R>', '>', ' ', "'<'"];
    if (inPlural) {
        pieces.push('#', "'#'", '# #');
    }
    let out = '';
    const n = Math.floor(random() * 3);
    for (let i = 0; i < n; i++) {
        out += pick(pieces);
    }
    return out;
}

// structured builds a valid pattern, nesting up to depth levels.
function structured(depth, inPlural) {
    let out = text(inPlural);
    const n = 1 + Math.floor(random() * 3);
    for (let i = 0; i < n; i++) {
        const kind = depth > 0 ? pick(['arg', 'number', 'plural', 'select', 'text']) : pick(['arg', 'number', 'text']);
        const s = space;
        if (kind === 'arg') {
            out += `{${s()}${pick(['n', 'k', 'x'])}${s()}}`;
        } else if (kind === 'number') {
            out += `{${s()}n${s()},${s()}number${s()}}`;
        } else if (kind === 'plural') {
            const cats = ['=0', '=1', '=-1', '=12', 'zero', 'one', 'two', 'few', 'many'].filter(() => random() < 0.3);
            cats.push('other');
            const body = cats.map((c) => `${s()}${c}${s()}{${structured(depth - 1, true)}}`).join('');
            out += `{${s()}n${s()},${s()}plural${s()},${body}${s()}}`;
        } else if (kind === 'select') {
            const ks = ['a', 'b', 'a_b', '1'].filter(() => random() < 0.4);
            ks.push('other');
            const body = ks.map((c) => `${s()}${c}${s()}{${structured(depth - 1, false)}}`).join('');
            out += `{${s()}k${s()},${s()}select${s()},${body}${s()}}`;
        }
        out += text(inPlural);
    }
    return out;
}

// mutate deletes, inserts or replaces one character.
function mutate(s) {
    const i = Math.floor(random() * (s.length + 1));
    const c = pick(['{', '}', "'", '#', ',', ' ', '=', 'x', '<']);
    switch (pick(['delete', 'insert', 'replace'])) {
        case 'delete':
            return s.slice(0, i) + s.slice(i + 1);
        case 'insert':
            return s.slice(0, i) + c + s.slice(i);
        default:
            return s.slice(0, i) + c + s.slice(i + 1);
    }
}

// argKinds maps each argument the pattern names to 'number' or 'string'.
function argKinds(elements, kinds) {
    for (const el of elements) {
        if ([TYPE.number, TYPE.plural, TYPE.date, TYPE.time].includes(el.type)) {
            kinds[el.value] = 'number';
        } else if ((el.type === TYPE.argument || el.type === TYPE.select) && !kinds[el.value]) {
            kinds[el.value] = 'string';
        }
        for (const opt of Object.values(el.options ?? {})) {
            argKinds(opt.value, kinds);
        }
    }
    return kinds;
}

function render(pattern, locale, args) {
    return new IntlMessageFormat(pattern, locale, undefined, options).format(args);
}

const corpus = [];
const seen = new Set();

function add(pattern, renders) {
    if (seen.has(pattern)) {
        return;
    }
    seen.add(pattern);
    let kinds;
    try {
        new IntlMessageFormat(pattern, 'en', undefined, options);
        kinds = argKinds(parse(pattern, options), {});
    } catch {
        corpus.push({ p: pattern, err: true });
        return;
    }
    const out = [];
    const done = new Set();
    for (const [locale, n, k] of renders) {
        const args = {};
        for (const [name, kind] of Object.entries(kinds)) {
            args[name] = kind === 'number' ? n : name === 'k' ? k : `<${name}>`;
        }
        const key = JSON.stringify([locale, args]);
        if (!done.has(key)) {
            done.add(key);
            out.push({ l: locale, a: args, w: render(pattern, locale, args) });
        }
    }
    corpus.push({ p: pattern, r: out });
}

for (const pattern of templates) {
    const renders = [];
    for (const locale of locales) {
        for (const n of numbers) {
            renders.push([locale, n, keys[renders.length % keys.length]]);
        }
    }
    add(pattern, renders);
}

const few = () => [0, 1, 1.5].map((n) => ['en', n, pick(keys)]);

// Valid ICU that msgfmt leaves out (its Error.Unsupported), and near misses FormatJS rejects.
const edges = [
    '{n, plural, =+1 {a} other {b}}',
    '{n, plural, =01 {a} other {b}}',
    '{n, plural, =-0 {a} other {b}}',
    '{n, plural, =9007199254740991 {a} other {b}}',
    '{n, plural, =9007199254740992 {a} other {b}}',
    '{n, plural, offset:1 other {#}}',
    '{n, plural, offset other {#}}',
    '{n, plural, other {#} offset {x}}',
    '{n, plural, foo {x} other {y}}',
    '{n, selectordinal, one {#st} other {#th}}',
    '{n, number, integer}',
    '{n, number, ::currency/EUR}',
    '{n, date}',
    '{n, time, short}',
    '{n, choice, other {x}}',
    '{0}',
    '{é}',
    '{n-m}',
    '{n.m}',
    '{k, select, é {x} other {y}}',
    '{k, select, a-b {x} other {y}}',
    '{k, select, =1 {x} other {y}}',
    '{n, plural, one {x}}',
    '{k, select, a {x}}',
    '{n, plural, one {a} one {b} other {c}}',
    '{n,\u00a0plural, other {x}}',
    '{\u200en\u2028}',
    '<a>{n}</a>',
];
for (const p of edges) {
    add(p, few());
}
for (let i = 0; i < 3000; i++) {
    const p = structured(1 + Math.floor(random() * 2), false);
    if (p.length > 90) {
        continue;
    }
    add(p, few());
    add(mutate(p), few());
}
for (let i = 0; i < 1000; i++) {
    let p = '';
    const n = 1 + Math.floor(random() * 10);
    for (let j = 0; j < n; j++) {
        p += pick(soup);
    }
    add(p, few());
}

process.stdout.write(`[\n${corpus.map((e) => JSON.stringify(e)).join(',\n')}\n]\n`);
