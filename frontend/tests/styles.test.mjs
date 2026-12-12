import assert from 'node:assert/strict'
import { readFile, readdir } from 'node:fs/promises'
import test from 'node:test'
import postcss from 'postcss'
import ts from 'typescript'
import { parse } from 'vue/compiler-sfc'

const src = new URL('../src/', import.meta.url)
const stylesheet = postcss.parse(await readFile(new URL('style.css', src), 'utf8'))

function declarations(selector) {
  const properties = new Map()
  stylesheet.walkRules(rule => {
    if (rule.selectors.includes(selector)) {
      rule.walkDecls(declaration => properties.set(declaration.prop, declaration.value))
    }
  })
  return properties
}

test('application and component template classes have stylesheet rules', async () => {
  const styledClasses = new Set()
  stylesheet.walkRules(rule => {
    for (const [, name] of rule.selector.matchAll(/\.([\w-]+)/g)) styledClasses.add(name)
  })

  const components = await readdir(new URL('components/', src))
  const files = ['App.vue', ...components.filter(name => name.endsWith('.vue')).map(name => 'components/' + name)]

  function assertStyled(value, filename) {
    for (const name of value.trim().split(/\s+/).filter(Boolean)) {
      assert.ok(styledClasses.has(name), `${filename} uses an unstyled class: ${name}`)
    }
  }

  function checkBinding(expression, filename) {
    if (ts.isStringLiteralLike(expression)) assertStyled(expression.text, filename)
    else if (ts.isObjectLiteralExpression(expression)) {
      for (const { name } of expression.properties) {
        assert.ok(name && (ts.isIdentifier(name) || ts.isStringLiteralLike(name)), `${filename} has a non-literal class key`)
        assertStyled(name.text, filename)
      }
    } else if (ts.isConditionalExpression(expression)) {
      checkBinding(expression.whenTrue, filename)
      checkBinding(expression.whenFalse, filename)
    } else if (ts.isArrayLiteralExpression(expression)) {
      for (const item of expression.elements) checkBinding(item, filename)
    } else {
      assert.fail(`${filename} has a class binding the test cannot resolve: ${expression.getText()}`)
    }
  }

  function checkClasses(node, filename) {
    for (const prop of node.props ?? []) {
      if (prop.type === 6 && prop.name === 'class' && prop.value) {
        assertStyled(prop.value.content, filename)
      } else if (prop.type === 7 && prop.name === 'bind' && prop.arg?.content === 'class' && prop.exp) {
        const source = ts.createSourceFile('class.ts', '(' + prop.exp.content + ')', ts.ScriptTarget.Latest, true)
        const statement = source.statements[0]
        assert.ok(ts.isExpressionStatement(statement) && ts.isParenthesizedExpression(statement.expression))
        checkBinding(statement.expression.expression, filename)
      }
    }
    for (const child of node.children ?? []) checkClasses(child, filename)
  }

  for (const filename of files) {
    const source = await readFile(new URL(filename, src), 'utf8')
    const { descriptor } = parse(source, { filename })
    checkClasses(descriptor.template.ast, filename)
  }
})

test('light and dark themes define the same tokens and required palette', () => {
  const light = declarations('[data-theme="light"]')
  const dark = declarations('[data-theme="dark"]')
  assert.deepEqual([...light.keys()].sort(), [...dark.keys()].sort())
  const palette = {
    '--titlebar-bg': ['#dcefeb', '#243d37'],
    '--toolbar-bg': ['#ffffff', '#202725'],
    '--sidebar-bg': ['#edf2f0', '#202a27'],
    '--sidebar-border': ['#d5dedb', '#35443f'],
    '--tab-track-bg': ['#e7eeeb', '#252f2c'],
    '--surface': ['#ffffff', '#191f1d'],
    '--surface-subtle': ['#ffffff', '#1d2421'],
    '--surface-raised': ['#fafafa', '#242d29'],
    '--grid-alt-row': ['#f5faff', '#202925'],
    '--border': ['#d3d3d3', '#35443f'],
    '--grid-line': ['#e5e5e5', '#303d38'],
    '--accent': ['#137f70', '#60c9b5'],
    '--selected-bg': ['#d7eee8', '#24453d'],
    '--selected-pill': ['#127362', '#267a6c'],
    '--status-bar-bg': ['#f3f3f3', '#202725'],
  }
  for (const [token, [lightValue, darkValue]] of Object.entries(palette)) {
    assert.equal(light.get(token), lightValue, `${token} in light mode`)
    assert.equal(dark.get(token), darkValue, `${token} in dark mode`)
  }
  assert.equal(light.get('color-scheme'), 'light')
  assert.equal(dark.get('color-scheme'), 'dark')
})

test('native window chrome allows dragging while preserving button interaction', () => {
  assert.equal(declarations('.window-chrome').get('--wails-draggable'), 'drag')
  assert.equal(declarations('button').get('--wails-draggable'), 'no-drag')
  assert.equal(declarations('input').get('--wails-draggable'), 'no-drag')
  assert.equal(declarations('.native-mac .window-title').get('padding-left'), '78px')
  assert.equal(declarations('.window-title').get('height'), '32px')
  assert.equal(declarations('.ribbon').get('height'), '58px')
})

test('grid styles preserve virtual row height, spacer height and scrolling headers', () => {
  assert.equal(declarations('.grid-viewport').get('overflow'), 'auto')
  const header = declarations('.data-grid thead th')
  assert.equal(header.get('position'), 'sticky')
  assert.equal(header.get('top'), '0')
  const rowNumber = declarations('.data-grid .row-number')
  assert.equal(rowNumber.get('position'), 'sticky')
  assert.equal(rowNumber.get('left'), '0')
  assert.match(declarations('.data-grid tbody tr:not(.grid-spacer) > *').get('height'), /^var\(--grid-row-height\b/)
  const spacer = declarations('.data-grid .grid-spacer td')
  for (const property of ['padding', 'border', 'line-height']) {
    assert.equal(spacer.get(property), '0')
  }
})

test('inspector DDL panel renders full SQL without truncation and provides bidirectional scrolling', async () => {
  const inspectorSource = await readFile(new URL('components/InspectorPanel.vue', src), 'utf8')
  assert.doesNotMatch(inspectorSource, /\.slice\(\s*0\s*,\s*8\s*\)/)
  assert.match(inspectorSource, /<pre class="ddl-code">\{\{\s*metadata\.ddl\s*\}\}<\/pre>/)
  assert.match(inspectorSource, /class="inspector-section inspector-ddl-section"/)

  const scroll = declarations('.inspector-scroll')
  assert.equal(scroll.get('display'), 'flex')
  assert.equal(scroll.get('flex-direction'), 'column')
  assert.equal(declarations('.inspector-summary').get('flex'), 'none')

  const ddlSection = declarations('.inspector-ddl-section')
  assert.equal(ddlSection.get('display'), 'flex')
  assert.equal(ddlSection.get('flex-direction'), 'column')
  assert.equal(ddlSection.get('flex'), '1')
  assert.equal(ddlSection.get('min-height'), '0')

  const ddlCode = declarations('.ddl-code')
  assert.equal(ddlCode.get('overflow'), 'auto')
  assert.equal(ddlCode.get('white-space'), 'pre')
  assert.equal(ddlCode.get('word-break'), 'normal')
  assert.equal(ddlCode.get('flex'), '1')
  assert.equal(ddlCode.get('min-height'), '200px')
})

test('SQL editor active line never obscures CodeMirror selection layer', () => {
  const light = declarations('[data-theme="light"]')
  const dark = declarations('[data-theme="dark"]')
  for (const token of [
    '--editor-active-line',
    '--editor-active-line-gutter',
    '--editor-selection',
    '--editor-selection-unfocused',
  ]) {
    assert.ok(light.has(token), `light theme missing ${token}`)
    assert.ok(dark.has(token), `dark theme missing ${token}`)
  }

  const alphaColor = /rgba?\([^)]*\/|rgba\(|#[0-9a-f]{8}/i
  assert.match(light.get('--editor-active-line'), alphaColor)
  assert.match(dark.get('--editor-active-line'), alphaColor)

  assert.equal(declarations('.editor-host .cm-editor .cm-activeLine').get('background'), 'var(--editor-active-line)')
  assert.equal(declarations('.editor-host .cm-editor .cm-activeLineGutter').get('background'), 'var(--editor-active-line-gutter)')
  assert.equal(
    declarations('.editor-host .cm-editor:has(.cm-selectionBackground) .cm-activeLine').get('background'),
    'transparent'
  )
  assert.equal(declarations('.editor-host .cm-editor .cm-selectionBackground').get('background'), 'var(--editor-selection-unfocused)')
  assert.equal(
    declarations('.editor-host .cm-editor.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground').get('background'),
    'var(--editor-selection)'
  )
})
