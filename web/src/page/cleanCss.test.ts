import { expect, test } from 'vitest'
import { freeBudget, NoPage, pageBudget } from './budget'
import { cleanValue, cssCleaner, readStyles, readsTheSame } from './cleanCss'
import type { ReadCss } from './cssItems'
import type { PageShape } from './cssSelector'
import { cssTokens } from './cssTokens'

const read = (css: string): ReadCss => readStyles(css, 6000) ?? { items: [], count: 0 }
const sheet = (css: string) => cssCleaner([read(css)]).sheet(read(css))
const inline = (css: string) => cssCleaner([read(css)]).declarations(read(css))

test('the styles of an ordinary page stay', () => {
  const css =
    ':root{--bg:#fff;--ring:0 0 0 2px rgba(0, 0, 0, .1);}' +
    '.card > a:hover,li:nth-child(2n+1)::before{color:var(--bg, red);box-shadow:var(--ring);content:"→";}' +
    'a[type="text"]{margin:0 auto!important;}' +
    '.grid{display:grid;grid-template-columns:repeat(auto-fit, minmax(200px, 1fr));gap:calc(1rem + 2px);}' +
    '.hero{background:linear-gradient(135deg, #667eea 0%, var(--bg) 100%);transform:translate(-50%, 0) rotate(3deg);}' +
    '@media (max-width: 600px){.grid{grid-template-columns:1fr;}}' +
    '@keyframes in{from{opacity:0;}50%,to{opacity:1;}}' +
    '.in{animation:in 1s cubic-bezier(.2, 0, 0, 1) forwards;}'
  expect(sheet(css.replace('→', '\\2192 ').replace('50%,', '50%, '))).toBe(css)
})

test.each([
  ['an import', '@import "https://a.example/x.css";'],
  ['an import by address', '@import url(https://a.example/x.css);'],
  ['a font', '@font-face{font-family:a;src:url(https://a.example/f)}'],
  ['another at-rule', '@namespace url(https://a.example);@page{margin:0}@property --a{syntax:"*"}'],
  ['a picture', 'a{background:url(https://a.example/x)}'],
  ['a quoted picture', 'a{background:url("https://a.example/x")}'],
  ['a picture written with an escape', 'a{background:u\\72l(https://a.example/x)}'],
  ['a picture in capitals', 'a{background:URL(//a.example)}'],
  ['a picture after a comment', 'a{background:/**/url(//a.example)}'],
  ['a data picture', 'a{background:url(data:image/png;base64,AAAA)}'],
  ['an image set', 'a{background:image-set("https://a.example/x" 1x)}'],
  ['an image by its vendor name', 'a{background:-webkit-image-set("//a.example" 1x)}'],
  ['other picture functions', 'a{background:image("//a.example");background-image:src("//a.example")}'],
  ['a cross fade', 'a{background:cross-fade(url(//a.example), red)}'],
  ['a cursor', 'a{cursor:url(//a.example), auto}'],
  ['a filter', 'a{filter:url(//a.example#a);backdrop-filter:blur(9px)}'],
  ['a binding', 'a{behavior:url(x);-moz-binding:url(x)}'],
  ['an unknown property', 'a{src:local(x);mask:none;will-change:transform}'],
  ['a selector that reads far', 'a:has(b){color:red}'],
  ['a selector with an open parenthesis', 'a:not(b{color:red}'],
  ['a value with an open parenthesis', 'a{color:rgb(1, 2}'],
  ['a value with an open quote', "a{content:'b}"],
  ['a list of a million columns', 'a{grid-template-columns:repeat(1000000, 1px)}'],
  ['a million columns through a variable', 'a{grid-row:var(--n);--b:repeat(var(--n), 1px)}'],
  ['a row far away', 'a{grid-row:1000000}'],
  ['columns of text, which take without end inside each other', 'div{columns:3;column-count:3;column-width:9px}'],
  ['a very large number', 'a{width:1e9px;height:99999999px}'],
  ['fine dashes', 'a{stroke-dasharray:.9}'],
  ['dashes in a unit that may be tiny', 'a{stroke-dasharray:1%}'],
  ['dashes that are counted out', 'a{stroke-dasharray:calc(9px - 8.999px)}'],
  ['a search in a value that may be long', 'a[style*="a"]{top:0}img[src^="a" i]{top:0}'],
  ['dashes by a variable', 'a{stroke-dasharray:var(--a)}'],
  ['a shape cut by many points', `a{clip-path:polygon(${'0 0,'.repeat(24)}0 0)}`],
  ['a background taken from the one around', 'a{background:inherit;all:inherit;box-shadow:var(--a, INHERIT)}'],
  ['a shape cut by a variable', 'a{clip-path:var(--a)}'],
])('%s is left out', (_, css) => {
  expect(sheet(css)?.replace(/@keyframes[^{]*\{\}/, '')).toBe('')
})

test('what is left out takes nothing else with it', () => {
  expect(sheet('@import "x";a{color:red;background:url(//a.example);margin:0}b{top:0}')).toBe(
    'a{color:red;margin:0;}b{top:0;}',
  )
  expect(sheet('@import "x";\na{color:red}')).toBe('a{color:red;}')
  expect(inline('color:red;background:url(//a.example);top:0')).toBe('color:red;top:0;')
  expect(inline('color:red}b{top:0')).toBe('color:red;')
})

test('a gradient of the page can be named by a shape', () => {
  expect(inline('fill:url(#sky)')).toBe('fill:url(#sky);')
  expect(inline('fill:url(a.svg#sky)')).toBe('')
})

test('variables made of variables stay, those that grow without end are left out', () => {
  const plain = ':root{--a:red;--b:var(--a);--c:linear-gradient(var(--a), var(--b));--d:var(--c), var(--c);}'
  expect(sheet(plain)).toBe(plain)
  const twice = Array.from({ length: 30 }, (_, n) => `--v${n + 1}:var(--v${n}) var(--v${n});`)
  const grown = sheet(`:root{--v0:red;${twice.join('')}}`)
  expect(grown).toContain('--v5:')
  expect(grown).not.toContain('--v12:')
  expect(sheet('.x{--a:var(--b) var(--b)}.y{--b:var(--a) var(--a)}')).toBe('')
})

test.each([
  '@media (max-width:600px){a{color:red;}}',
  '@media only screen and (max-width: 600px){a{color:red;}}',
  '@media screen and (min-width:1px) and (max-width:9px), print{a{color:red;}}',
  '@media (400px <= width <= 700px){a{color:red;}}',
  '@media (width < 600px){a{color:red;}}',
  '@media not all and (monochrome){a{color:red;}}',
  '@media (min-width:calc(10em + 5px)){a{color:red;}}',
  '@media (aspect-ratio: 16 / 9) or (min-resolution:1.5dppx){a{color:red;}}',
  '@MEDIA (prefers-color-scheme:dark){a{color:red;}}',
  '@supports (display:grid){a{color:red;}}',
  '@supports not (color: color-mix(in srgb, red, blue)){a{color:red;}}',
  '@layer base, parts;@layer base{a{color:red;}}',
  '@container side (max-width:400px){a{color:red;}}',
])('the group %s stays', (css) => {
  expect(sheet(css)).toBe(css)
})

test('nested rules are written out one by one', () => {
  expect(sheet('.a,.b{color:red;&:hover{top:0}h3 &{top:1px}.c,> p{top:2px}@media(width<9px){top:3px}}')).toBe(
    '.a,.b{color:red;}.a:hover,.b:hover{top:0;}h3 .a,h3 .b{top:1px;}.a .c,.b .c,.a > p,.b > p{top:2px;}' +
      '@media (width < 9px){.a,.b{top:3px;}}',
  )
  const many = `${Array.from({ length: 100 }, (_, n) => `.a${n}`).join()}{${'b{top:0}'.repeat(900)}}`
  expect(sheet(many)?.length).toBeLessThan(100_000)
})

test('one selector that is left out takes no other with it', () => {
  expect(sheet('a:has(b), .c, d::-webkit-x{top:0}')).toBe('.c{top:0;}')
  expect(sheet('.md\\:flex, .w-1\\/2, [title="a,b"]{top:0}')).toBe('.md\\3a flex,.w-1\\2f 2,[title="a,b"]{top:0;}')
})

test('fields are styled by the names they are drawn with', () => {
  expect(sheet('form input[type="text"], .input, #t:checked ~ label, input[checked]{top:0}')).toBe(
    'x-form x-input[type="text"],.input,#t[data-checked] ~ label,x-input[data-checked]{top:0;}',
  )
})

test('a picture leaves the rest of the background, and gray where it was all there was', () => {
  expect(sheet('a{background:linear-gradient(red, blue), url("//a.example/;}") center/cover}')).toBe(
    'a{background:linear-gradient(red, blue), none center / cover;}',
  )
  expect(sheet('a{color:white;background:url(data:image/png;base64,AA) center/cover}')).toBe(
    'a{background-color:gray;color:white;}',
  )
  expect(sheet('a{background-color:navy;background-image:url(//a.example);background-size:cover}')).toBe(
    'a{background-color:navy;background-size:cover;}',
  )
  expect(sheet(':root{--a:url(https://a.example/x)}')).toBe(':root{--a:none;}')
  const cleaner = cssCleaner([])
  cleaner.sheet(read('a{background:red}'))
  expect(cleaner.lostPicture()).toBe(false)
  cleaner.sheet(read('a{background:url(//a.example)}'))
  expect(cleaner.lostPicture()).toBe(true)
})

test('words with a mark that could end the style are kept, without the mark', () => {
  expect(sheet('a{content:"</style><b>"}')).toBe('a{content:"\\3c /style\\3e \\3c b\\3e ";}')
  expect(sheet('a[b="</style>"]{top:0}</style>{top:0}')).toBe('a[b="\\3c /style\\3e "]{top:0;}')
  expect(sheet('@media (a</style>){a{top:0}}')).not.toContain('</')
})

test('what waits for a script to appear is shown', () => {
  const css = '.r{opacity:0;top:9px}.r.on{opacity:1;top:0}'
  const shown = (text: string, used: boolean) =>
    cssCleaner([read(text)], undefined, freeBudget(), () => used).sheet(read(text))
  expect(shown(css, false)).toBe('.r{opacity:0;top:9px;}.r.on,.r{opacity:1;top:0;}')
  expect(shown(css, true)).toBe('.r{opacity:0;top:9px;}.r.on{opacity:1;top:0;}')
  expect(shown(css.replace('top:9px', 'position:fixed'), false)).not.toContain('.r.on,.r')
})

test('an animation can always be stopped by the rule for reduced motion', () => {
  expect(inline('animation:spin 1s infinite !important')).toBe('animation:spin 1s infinite;')
})

test('too many rules, or rules too deep, are no page', () => {
  expect(readStyles('a{top:0}'.repeat(100), 100)).toBeNull()
  expect(readStyles('@media all{'.repeat(20), 100)).toBeNull()
})

const PARTS = [
  '/*',
  '-',
  '"',
  '\\"',
  "\\'",
  '\\',
  '\\a',
  '--a:',
  '[a',
  'a ',
  '(',
  ':',
  '<!--',
  '<!-',
  'url(',
  'url( ',
  '!important',
  '1e',
  '#',
  '@',
  '.5',
  '&',
]

test.each(PARTS)('many %s are read in one pass', (part) => {
  const steps = (size: number) => cssTokens(`a{b:"c";d:${part.repeat(size / part.length)}}`).steps
  expect(steps(80_000)).toBeLessThan(80_000 * 14)
  expect(steps(80_000) / steps(20_000)).toBeLessThan(4.2)
})

test('a comment is never made of what stood around something left out', () => {
  const css = 'p{transition:/!important*;content:"*/}p{background:url(//a.example)}"}'
  expect(sheet(css)).toBe('p{content:"\\2a /}p{background:url(//a.example)}";}')
  expect(sheet('p{animation:a /!important* b}')).toBe('')
  expect(sheet('p{margin:1/**/2;padding:a/**/b;top:u/**/rl(//a.example)}')).toBe('p{margin:1 2;padding:a b;}')
  expect(sheet('p{margin:1px*/**/2;width:calc(4px / * 2)}')).toBe('p{margin:1px * 2;width:calc(4px / * 2);}')
})

test('a comment between two parts is as if it were not there, and joins nothing', () => {
  expect(sheet('/**/a/* b */:hover/**/{/**/top/**/:/**/0/**/}/**/')).toBe('a:hover{top:0;}')
  expect(sheet('a/**/b{top:0}.a/**/.b{top:0}')).toBe('.a.b{top:0;}')
  expect(sheet('/**/'.repeat(20_000))).toBe('')
})

test('words with no end on their line take only their own declaration with them', () => {
  expect(sheet('a{content:"b\nc;top:0}d{left:0}')).toBe('a{top:0;}d{left:0;}')
})

test('styles that would be read in another way are found', () => {
  expect(readsTheSame('p{top:0;}', ['left:0;'], 9)).toBe(true)
  for (const css of [
    'p{transition:/*;}',
    'p{background:url(//a.example);}',
    'p{top:0}',
    'p{content:"</style>";}',
    '@import "a";',
    'p{columns:2;}',
    '}p{top:0;}',
  ])
    expect(readsTheSame(css, [], 9)).toBe(false)
  expect(readsTheSame('', ['top:0;background:url(//a.example);'], 9)).toBe(false)
  expect(readsTheSame('', ['top:0;}p{left:0;'], 9)).toBe(false)
})

test('a value of an attribute is written from what was read', () => {
  expect(cleanValue('rotate(45 4 4)')).toBe('rotate(45 4 4)')
  expect(cleanValue('red/**/url(//a.example)')).toBeNull()
  expect(cleanValue('1px;color:red')).toBeNull()
})

const LARGE: PageShape = {
  elements: 2900,
  depth: 5,
  siblings: 2900,
  letters: 2900,
  lines: () => 2900,
  count: (kind) => ({ class: 900, tag: 2900, id: 1 })[kind],
  within: () => 2900,
}
const within = (page: PageShape, css: string) =>
  cssCleaner(
    [read(css)],
    page,
    pageBudget(() => 0),
  ).sheet(read(css))
const times = (count: number, of: (n: number) => string) => Array.from({ length: count }, (_, n) => of(n)).join('')

test.each([
  ['siblings', (n: number) => `i ~ .a${n}{top:0}`, 100],
  ['siblings of siblings', () => 'i~i~i{top:0}', 1],
  ['siblings inside a list', (n: number) => `:not(.a${n}~i){top:0}`, 100],
  ['counted places', (n: number) => `i:nth-last-child(${n}n+1){top:0}`, 3000],
  ['shadows', () => 'i{box-shadow:0 0 9px red}', 1],
  ['gradients', () => 'i{background:linear-gradient(red,blue)}', 1],
  ['gradients by a variable', () => `:root{--a:${'linear-gradient(red,blue),'.repeat(9)}red}i{background:var(--a)}`, 1],
  ['shadows that move', () => '@keyframes a{to{box-shadow:0 0 9px 1px red,0 0 9px red}}.a{animation:a 1s}', 1],
  ['animations', () => 'i{animation:a 1s infinite}', 1],
  ['animations after none', () => 'i{animation:none,a 1s infinite}', 1],
  ['gradients after none', () => 'i{background:none,linear-gradient(red,blue)}', 1],
  ['gradients of a list', () => 'i{list-style-image:linear-gradient(red,blue)}', 1],
  ['dashes', () => 'i{stroke-dasharray:9 9}', 1],
  ['dashes from the one around them', () => '#a{stroke-dasharray:9 9}', 1],
  ['shadows of words from the one around them', () => '#a{text-shadow:0 0 9px red}', 1],
  ['shapes cut by points', () => 'i{clip-path:polygon(0 0,9px 0,9px 9px,0 9px,0 3px,2px 2px)}', 1],
  ['counted elements of a kind', (n: number) => `i:nth-of-type(${n}n+1){top:0}`, 4],
  ['first elements of a kind', () => ':first-of-type{top:0}', 4],
  ['last elements of a kind', () => ':last-of-type{top:0}', 4],
  ['only elements of a kind', () => ':not(:only-of-type){top:0}', 4],
])('many %s over many elements are no page, and a page when there are few', (_, rule, count) => {
  expect(() => within(LARGE, times(count, rule))).toThrow(NoPage)
  expect(sheet(rule(1))).toContain('{')
})

test('one shadow with a large blur costs as much as many', () => {
  const few: PageShape = {
    elements: 100,
    depth: 5,
    siblings: 100,
    letters: 100,
    lines: () => 100,
    count: () => 100,
    within: () => 100,
  }
  const css = (blur: number) => `i{box-shadow:0 0 ${blur}px red}`
  expect(within(few, css(30))).toContain('30px')
  expect(() => within(few, css(900))).toThrow(NoPage)
})

test('what a few elements draw anew at each step counts for each of them, in any order', () => {
  const few: PageShape = {
    elements: 100,
    depth: 5,
    siblings: 100,
    letters: 100,
    lines: () => 100,
    count: () => 100,
    within: () => 100,
  }
  const steps = (shadows: number) => `@keyframes a{to{box-shadow:${Array(shadows).fill('0 0 9px red').join()}}}`
  const moves = 'i{animation:a 1s}'
  expect(within(few, steps(2) + moves)).toContain('9px')
  expect(() => within(few, steps(12) + moves)).toThrow(NoPage)
  expect(() => within(few, moves + steps(12))).toThrow(NoPage)
})

const ONE: PageShape = {
  elements: 9,
  depth: 3,
  siblings: 9,
  letters: 9,
  lines: () => 9,
  count: () => 1,
  within: () => 1,
}

test('shadows of words count for every letter of the page', () => {
  const css = `p{text-shadow:${Array(20).fill('0 0 9px red').join()}}`
  expect(within(ONE, css)).toContain('9px')
  expect(() => within({ ...ONE, letters: 200_000 }, css)).toThrow(NoPage)
})

test('dashes count by the length of the lines and their own', () => {
  const long = { ...ONE, lines: () => 5_000_000 }
  expect(within(long, 'p{stroke-dasharray:4}')).toContain('4')
  expect(() => within(long, 'p{stroke-dasharray:1}')).toThrow(NoPage)
  expect(within(ONE, 'p{stroke-dasharray:1}')).toContain('1')
})

test('a search in values counts by the length of what is sought', () => {
  const css = (length: number) => `[title*="${'a'.repeat(length)}" i]{top:0}`.repeat(20)
  expect(within(LARGE, css(9))).toContain('title')
  expect(() => within(LARGE, css(900))).toThrow(NoPage)
})

test('what costs nothing is not counted', () => {
  const css = 'i{animation:none;animation-delay:1s;transition-property:color;background:none;box-shadow:none;}'
  expect(within(LARGE, css)).toBe(css)
})

test('a transition of very many elements is left out, the rest stays', () => {
  expect(within(LARGE, 'i{transition:all 1s;color:red}')).toBe('i{color:red;}')
})

test.each([
  ['a place counted among others', ':nth-child(2n+1 of i){top:0}', ''],
  ['one counter of all levels', 'i::before{content:counters(a, ".") " ";}', 'i::before{content:counters(a, ".") " ";}'],
  ['counters of all levels, again and again', 'i::before{content:counters(a,"aaaa") counters(a,"b")}', ''],
  ['long words again and again', `:root{--a:"${'a'.repeat(300)}"}i::before{content:var(--a) var(--a) var(--a)}`, null],
  [
    'columns in columns by a variable',
    `:root{--a:${'1px '.repeat(90)}}a{grid-template-columns:repeat(199,var(--a))}`,
    null,
  ],
])('%s', (_, css, expected) => {
  if (expected === null) expect(sheet(css)).not.toMatch(/content|grid/)
  else expect(sheet(css)).toBe(expected)
})
