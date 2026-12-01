// @vitest-environment jsdom

import JSZip from 'jszip'
import { expect, test } from 'vitest'
import { ArchiveTooLarge } from '../archive'
import {
  MAX_COLS,
  MAX_MERGES,
  MAX_ROWS,
  MAX_SHEETS,
  MAX_XFS,
  readWorkbook,
  type Sheet,
  WorkbookUnreadable,
} from './read'

const M = 'http://schemas.openxmlformats.org/spreadsheetml/2006/main'
const O = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships'
const P = 'http://schemas.openxmlformats.org/package/2006/relationships'

function esc(value: string): string {
  return value.replace(/[&<>"]/g, (char) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' })[char] ?? char)
}

function workbookXml(sheets: { name: string; rid: string; state?: string }[], date1904 = false): string {
  const sheetTags = sheets
    .map(
      (sheet) =>
        `<sheet name="${esc(sheet.name)}" sheetId="1"${sheet.state ? ` state="${sheet.state}"` : ''} r:id="${sheet.rid}"/>`,
    )
    .join('')
  return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<workbook xmlns="${M}" xmlns:r="${O}">${date1904 ? '<workbookPr date1904="1"/>' : ''}<sheets>${sheetTags}</sheets></workbook>`
}

function relsXml(targets: Record<string, string>): string {
  const tags = Object.entries(targets)
    .map(([id, target]) => `<Relationship Id="${id}" Type="${O}/worksheet" Target="${target}"/>`)
    .join('')
  return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="${P}">${tags}</Relationships>`
}

function sheetXml(inner: string): string {
  return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<worksheet xmlns="${M}"><sheetData>${inner}</sheetData></worksheet>`
}

async function xlsx(parts: Record<string, string>): Promise<ArrayBuffer> {
  const zip = new JSZip()
  for (const [path, content] of Object.entries(parts)) zip.file(path, content)
  return zip.generateAsync({ type: 'arraybuffer' })
}

const SIMPLE = {
  'xl/workbook.xml': workbookXml([{ name: 'Plan', rid: 'rId1' }]),
  'xl/_rels/workbook.xml.rels': relsXml({ rId1: 'worksheets/sheet1.xml' }),
  'xl/worksheets/sheet1.xml': sheetXml('<row r="1"><c r="A1"><v>7</v></c></row>'),
}

test('reads numbers, shared strings with runs, inline strings, booleans, errors and cached formula values', async () => {
  const workbook = await readWorkbook(
    await xlsx({
      ...SIMPLE,
      'xl/sharedStrings.xml': `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<sst xmlns="${M}"><si><t>Revenue</t></si><si><r><rPr/><t>Q</t></r><r><t>1</t></r></si></sst>`,
      'xl/worksheets/sheet1.xml': sheetXml(`
        <row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c></row>
        <row r="2"><c r="A2" t="inlineStr"><is><t>typed in</t></is></c><c r="B2" t="b"><v>1</v></c></row>
        <row r="3"><c r="A3" t="e"><v>#DIV/0!</v></c><c r="B3"><f>A2+B2</f><v>7.5</v></c></row>
        <row r="4"><c r="A4" t="str"><v>shipped</v></c></row>`),
    }),
  )
  const sheet = workbook.sheets[0] as Sheet
  expect(sheet.rows.map((row) => row.r)).toEqual([0, 1, 2, 3])
  const values = sheet.rows.flatMap((row) => row.cells.map((cell) => cell.value))
  expect(values).toEqual([
    { kind: 'text', text: 'Revenue' },
    { kind: 'text', text: 'Q1' },
    { kind: 'text', text: 'typed in' },
    { kind: 'boolean', value: true },
    { kind: 'error', text: '#DIV/0!' },
    { kind: 'number', value: 7.5 },
    { kind: 'text', text: 'shipped' },
  ])
  expect(workbook.date1904).toBe(false)
})

test('reads merges, column widths and custom number formats through cell styles', async () => {
  const workbook = await readWorkbook(
    await xlsx({
      ...SIMPLE,
      'xl/styles.xml': `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<styleSheet xmlns="${M}"><numFmts count="1"><numFmt numFmtId="164" formatCode="0.0%"/></numFmts>
<cellXfs count="2"><xf numFmtId="0"/><xf numFmtId="164"/></cellXfs></styleSheet>`,
      'xl/worksheets/sheet1.xml': `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<worksheet xmlns="${M}"><cols><col min="2" max="3" width="12.5"/></cols><sheetData>
<row r="1"><c r="A1" s="1"><v>0.125</v></c><c r="B1"/></row></sheetData>
<mergeCells count="1"><mergeCell ref="A1:B2"/></mergeCells></worksheet>`,
    }),
  )
  const sheet = workbook.sheets[0] as Sheet
  expect(sheet.merges).toEqual([{ row: 0, col: 0, rows: 2, cols: 2 }])
  expect(sheet.widths.get(1)).toBe(12.5)
  expect(sheet.widths.get(2)).toBe(12.5)
  expect(sheet.widths.has(0)).toBe(false)
  expect(sheet.rows[0]?.cells[0]?.fmt).toBe(164)
  expect(workbook.formats.get(164)).toBe('0.0%')
})

test('skips hidden sheets and honours date1904', async () => {
  const workbook = await readWorkbook(
    await xlsx({
      'xl/workbook.xml': workbookXml(
        [
          { name: 'Hidden', rid: 'rId1', state: 'hidden' },
          { name: 'Very hidden', rid: 'rId2', state: 'veryHidden' },
          { name: 'Plan', rid: 'rId3' },
        ],
        true,
      ),
      'xl/_rels/workbook.xml.rels': relsXml({
        rId1: 'worksheets/sheet1.xml',
        rId2: 'worksheets/sheet2.xml',
        rId3: 'worksheets/sheet3.xml',
      }),
      'xl/worksheets/sheet1.xml': sheetXml('<row r="1"><c r="A1"><v>1</v></c></row>'),
      'xl/worksheets/sheet2.xml': sheetXml('<row r="1"><c r="A1"><v>2</v></c></row>'),
      'xl/worksheets/sheet3.xml': sheetXml('<row r="1"><c r="A1"><v>3</v></c></row>'),
    }),
  )
  expect(workbook.sheets.map((sheet) => sheet.name)).toEqual(['Plan'])
  expect(workbook.date1904).toBe(true)
})

test('marks rows, columns and sheets past the limits as cut', async () => {
  const colName = (col: number): string => {
    let name = ''
    let rest = col + 1
    while (rest > 0) {
      rest -= 1
      name = String.fromCharCode(65 + (rest % 26)) + name
      rest = Math.floor(rest / 26)
    }
    return name
  }
  const manyRows = Array.from(
    { length: MAX_ROWS + 2 },
    (_, i) => `<row r="${i + 1}"><c r="A${i + 1}"><v>${i}</v></c></row>`,
  ).join('')
  const wide = `<row r="1">${Array.from({ length: MAX_COLS + 2 }, (_, i) => `<c r="${colName(i)}1"><v>${i}</v></c>`).join('')}</row>`
  const cut = await readWorkbook(
    await xlsx({
      'xl/workbook.xml': workbookXml(
        Array.from({ length: MAX_SHEETS + 2 }, (_, i) => ({ name: `S${i + 1}`, rid: `rId${i + 1}` })),
      ),
      'xl/_rels/workbook.xml.rels': relsXml(
        Object.fromEntries(
          Array.from({ length: MAX_SHEETS + 2 }, (_, i) => [`rId${i + 1}`, `worksheets/sheet${i + 1}.xml`]),
        ),
      ),
      'xl/worksheets/sheet1.xml': sheetXml(manyRows),
      'xl/worksheets/sheet2.xml': sheetXml(wide),
      ...Object.fromEntries(
        Array.from({ length: MAX_SHEETS }, (_, i) => [
          `xl/worksheets/sheet${i + 3}.xml`,
          sheetXml(`<row r="1"><c r="A1"><v>${i}</v></c></row>`),
        ]),
      ),
    }),
  )
  expect(cut.cutSheets).toBe(true)
  expect(cut.sheets).toHaveLength(MAX_SHEETS)
  expect(cut.sheets[0]?.cutRows).toBe(true)
  expect(cut.sheets[0]?.rows).toHaveLength(MAX_ROWS)
  expect(cut.sheets[1]?.cutCols).toBe(true)
  expect(cut.sheets[1]?.rows[0]?.cells).toHaveLength(MAX_COLS)
})

test('a merge past the limits is clipped, a reversed one is skipped, and their count is capped', async () => {
  const sheetWith = (inner: string): Record<string, string> => ({
    'xl/workbook.xml': workbookXml([{ name: 'Plan', rid: 'rId1' }]),
    'xl/_rels/workbook.xml.rels': relsXml({ rId1: 'worksheets/sheet1.xml' }),
    'xl/worksheets/sheet1.xml': `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>\n<worksheet xmlns="${M}"><sheetData><row r="1"><c r="A1"><v>1</v></c></row></sheetData>${inner}</worksheet>`,
  })
  const clipped = await readWorkbook(
    await xlsx(
      sheetWith(
        `<mergeCells count="3"><mergeCell ref="A1:XFD1048576"/><mergeCell ref="B2:A1"/><mergeCell ref="A0:B2"/></mergeCells>`,
      ),
    ),
  )
  expect(clipped.sheets[0]?.merges).toEqual([{ row: 0, col: 0, rows: MAX_ROWS, cols: MAX_COLS }])

  const many = `<mergeCells count="${MAX_MERGES + 1}">${'<mergeCell ref="A1"/>'.repeat(MAX_MERGES + 1)}</mergeCells>`
  const capped = await readWorkbook(await xlsx(sheetWith(many)))
  expect(capped.sheets[0]?.merges).toHaveLength(MAX_MERGES)

  const noMin = await readWorkbook(
    await xlsx(
      sheetWith(
        `<cols><col min="-2147483648" max="1" width="10"/><col max="3" width="9"/><col min="2" max="3" width="12.5"/></cols>`,
      ),
    ),
  )
  expect(noMin.sheets[0]?.widths.has(0)).toBe(false)
  expect(noMin.sheets[0]?.widths.get(1)).toBe(12.5)
  expect(noMin.sheets[0]?.widths.get(2)).toBe(12.5)
})

test('a row numbered zero is placed by order, and a merge anchored at it is skipped', async () => {
  const workbook = await readWorkbook(
    await xlsx({
      'xl/workbook.xml': workbookXml([{ name: 'Plan', rid: 'rId1' }]),
      'xl/_rels/workbook.xml.rels': relsXml({ rId1: 'worksheets/sheet1.xml' }),
      'xl/worksheets/sheet1.xml': `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>\n<worksheet xmlns="${M}"><sheetData><row r="0"><c r="B2"><v>7</v></c></row><row r="3"><c r="A3"><v>8</v></c></row></sheetData><mergeCells count="1"><mergeCell ref="A0:B2"/></mergeCells></worksheet>`,
    }),
  )
  expect(workbook.sheets[0]?.rows).toEqual([
    { r: 0, cells: [{ col: 1, fmt: 0, xf: -1, value: { kind: 'number', value: 7 } }] },
    { r: 2, cells: [{ col: 0, fmt: 0, xf: -1, value: { kind: 'number', value: 8 } }] },
  ])
  expect(workbook.sheets[0]?.merges).toEqual([])
})

test('positions cells and rows without a reference by order', async () => {
  const workbook = await readWorkbook(
    await xlsx({
      ...SIMPLE,
      'xl/worksheets/sheet1.xml': sheetXml('<row><c><v>1</v></c><c><v>2</v></c></row><row><c><v>3</v></c></row>'),
    }),
  )
  const sheet = workbook.sheets[0] as Sheet
  expect(sheet.rows.map((row) => row.r)).toEqual([0, 1])
  expect(sheet.rows[0]?.cells.map((cell) => cell.col)).toEqual([0, 1])
  expect(sheet.rows[1]?.cells[0]?.col).toBe(0)
})

test('a missing or malformed part fails clean', async () => {
  const broken = await xlsx({
    'xl/workbook.xml': '<?xml version="1.0"?><workbook xmlns="',
    'xl/_rels/workbook.xml.rels': relsXml({ rId1: 'worksheets/sheet1.xml' }),
  })
  await expect(readWorkbook(broken)).rejects.toThrow(WorkbookUnreadable)
  const empty = await xlsx({})
  await expect(readWorkbook(empty)).rejects.toThrow(WorkbookUnreadable)
})

test('a workbook with no readable sheet fails clean', async () => {
  const workbook = await xlsx({
    'xl/workbook.xml': workbookXml([{ name: 'Hidden', rid: 'rId1', state: 'hidden' }]),
    'xl/_rels/workbook.xml.rels': relsXml({ rId1: 'worksheets/sheet1.xml' }),
    'xl/worksheets/sheet1.xml': sheetXml('<row r="1"><c r="A1"><v>1</v></c></row>'),
  })
  await expect(readWorkbook(workbook)).rejects.toThrow(WorkbookUnreadable)
})

test('an archive over the budget fails as too large, not unreadable', async () => {
  const zip = new JSZip()
  for (let i = 0; i < 2100; i++) zip.file(`xl/part${i}.xml`, 'x')
  const bytes = await zip.generateAsync({ type: 'arraybuffer' })
  await expect(readWorkbook(bytes)).rejects.toThrow(ArchiveTooLarge)
})

test('reads fonts, fills, borders and alignment into cell styles', async () => {
  const workbook = await readWorkbook(
    await xlsx({
      ...SIMPLE,
      'xl/styles.xml': `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<styleSheet xmlns="${M}">
<fonts count="2"><font><b/><i/><u/><sz val="14"/><color rgb="FFFF0000"/></font><font><b val="0"/><sz val="900"/><color theme="1" tint="-0.25"/></font></fonts>
<fills count="2"><fill><patternFill patternType="solid"><fgColor indexed="44"/><bgColor indexed="64"/></patternFill></fill><fill><patternFill patternType="none"/></fill></fills>
<borders count="2"><border><left style="thin"/><top style="medium"><color rgb="FF00FF00"/></top></border><border><diagonal style="dotted"/></border></borders>
<cellXfs count="2"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" applyAlignment="1"><alignment horizontal="center" vertical="center"/></xf><xf numFmtId="0" fontId="1" fillId="1" borderId="1"/></cellXfs></styleSheet>`,
      'xl/worksheets/sheet1.xml': sheetXml(
        '<row r="1" ht="24"><c r="A1" s="0"><v>7</v></c><c r="B1" s="1"><v>8</v></c><c r="C1" s="99"><v>9</v></c></row>',
      ),
    }),
  )
  expect(workbook.xfs).toEqual([
    'font-weight:700;font-style:italic;text-decoration:underline;font-size:14pt;color:#FF0000;background:#99CCFF;border-top:2px solid #00FF00;border-left:1px solid #000000;text-align:center;vertical-align:middle',
    'color:#000000',
  ])
  const row = workbook.sheets[0]?.rows[0]
  expect(row?.ht).toBe(24)
  expect(row?.cells.map((cell) => cell.xf)).toEqual([0, 1, -1])
  expect(row?.cells[2]?.fmt).toBe(0)
})

test('theme colors come from the theme part with the spreadsheet index order and tint', async () => {
  const A = 'http://schemas.openxmlformats.org/drawingml/2006/main'
  const workbook = await readWorkbook(
    await xlsx({
      'xl/workbook.xml': workbookXml([{ name: 'Plan', rid: 'rId1' }]),
      'xl/_rels/workbook.xml.rels': `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="${P}"><Relationship Id="rId1" Type="${O}/worksheet" Target="worksheets/sheet1.xml"/><Relationship Id="rId9" Type="${O}/theme" Target="theme/theme1.xml"/></Relationships>`,
      'xl/theme/theme1.xml': `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<a:theme xmlns:a="${A}"><a:themeElements><a:clrScheme name="Test">
<a:dk1><a:sysClr val="windowText" lastClr="111111"/></a:dk1>
<a:lt1><a:srgbClr val="EEEEEE"/></a:lt1>
<a:dk2><a:srgbClr val="123456"/></a:dk2>
<a:lt2><a:srgbClr val="654321"/></a:lt2>
<a:accent1><a:srgbClr val="4472C4"/></a:accent1>
</a:clrScheme></a:themeElements></a:theme>`,
      'xl/styles.xml': `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<styleSheet xmlns="${M}"><fonts count="3">
<font><color theme="0"/></font>
<font><color theme="1" tint="0.5"/></font>
<font><color theme="4"/></font>
</fonts><cellXfs count="3"><xf numFmtId="0" fontId="0"/><xf numFmtId="0" fontId="1"/><xf numFmtId="0" fontId="2"/></cellXfs></styleSheet>`,
      'xl/worksheets/sheet1.xml': sheetXml(
        '<row r="1"><c r="A1" s="0"><v>1</v></c><c r="B1" s="1"><v>2</v></c><c r="C1" s="2"><v>3</v></c></row>',
      ),
    }),
  )
  expect(workbook.xfs).toEqual(['color:#EEEEEE', 'color:#888888', 'color:#4472C4'])
})

test('colors that say nothing valid leave the css, and none of the css can fetch or run anything', async () => {
  const workbook = await readWorkbook(
    await xlsx({
      ...SIMPLE,
      'xl/styles.xml': `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<styleSheet xmlns="${M}"><fonts count="1"><font><color rgb="url(https://evil.example/x)"/><sz val="not-a-number"/></font></fonts>
<fills count="1"><fill><patternFill patternType="solid"><fgColor rgb="javascript:alert(1)"/></patternFill></fill></fills>
<borders count="1"><border><left style="expression(alert(1))"><color rgb="FFFF1122"/></left></border></borders>
<cellXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellXfs></styleSheet>`,
      'xl/worksheets/sheet1.xml': sheetXml('<row r="1"><c r="A1" s="0"><v>1</v></c></row>'),
    }),
  )
  expect(workbook.xfs).toEqual(['border-left:1px solid #FF1122'])
  expect(workbook.xfs.join('')).not.toMatch(/url\(|javascript:|expression\(|</)
})

test('styles past the cap are dropped and cells pointing past them fall back', async () => {
  const many = `<xf numFmtId="0"/>`.repeat(MAX_XFS + 5)
  const workbook = await readWorkbook(
    await xlsx({
      ...SIMPLE,
      'xl/styles.xml': `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><styleSheet xmlns="${M}"><cellXfs count="${MAX_XFS + 5}">${many}</cellXfs></styleSheet>`,
      'xl/worksheets/sheet1.xml': sheetXml(
        `<row r="1"><c r="A1" s="0"><v>1</v></c><c r="B1" s="${MAX_XFS + 4}"><v>2</v></c></row>`,
      ),
    }),
  )
  expect(workbook.xfs).toHaveLength(MAX_XFS)
  expect(workbook.sheets[0]?.rows[0]?.cells.map((cell) => cell.xf)).toEqual([0, -1])
})

test('disabled font values stay off and a tint on any colour moves HLS luminance', async () => {
  const workbook = await readWorkbook(
    await xlsx({
      ...SIMPLE,
      'xl/styles.xml': `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<styleSheet xmlns="${M}"><fonts count="1"><font><b val="false"/><i/><u val="none"/><color rgb="FF8080FF" tint="-0.5"/></font></fonts>
<cellXfs count="1"><xf numFmtId="0" fontId="0"/></cellXfs></styleSheet>`,
    }),
  )
  expect(workbook.xfs).toEqual(['font-style:italic;color:#0000C0'])
})

test('a styled blank cell is kept and an empty row with a height is kept', async () => {
  const workbook = await readWorkbook(
    await xlsx({
      ...SIMPLE,
      'xl/styles.xml': `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<styleSheet xmlns="${M}"><fills count="1"><fill><patternFill patternType="solid"><fgColor rgb="FFFFF3E0"/></patternFill></fill></fills>
<cellXfs count="1"><xf numFmtId="0" fillId="0" applyFill="1"/></cellXfs></styleSheet>`,
      'xl/worksheets/sheet1.xml': sheetXml(
        '<row r="1"><c r="A1" s="0"><v>1</v></c><c r="B1" s="0"/><c r="C1"/></row><row r="2" ht="36"/>',
      ),
    }),
  )
  expect(workbook.sheets[0]?.rows).toEqual([
    {
      r: 0,
      ht: undefined,
      cells: [
        { col: 0, fmt: 0, xf: 0, value: { kind: 'number', value: 1 } },
        { col: 1, fmt: 0, xf: 0, value: { kind: 'text', text: '' } },
      ],
    },
    { r: 1, ht: 36, cells: [] },
  ])
})
