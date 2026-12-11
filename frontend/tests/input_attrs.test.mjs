import assert from 'node:assert/strict'
import { readFile, readdir } from 'node:fs/promises'
import test from 'node:test'
import postcss from 'postcss'
import { parse } from 'vue/compiler-sfc'

const src = new URL('../src/', import.meta.url)
const NON_TEXT_TYPES = new Set(['checkbox', 'radio', 'button', 'submit', 'reset', 'file'])

function staticAttr(node, name) {
  for (const prop of node.props ?? []) {
    if (prop.type === 6 && prop.name === name) {
      return prop.value?.content ?? ''
    }
  }
  return undefined
}

async function vueFiles() {
  const components = await readdir(new URL('components/', src))
  return ['App.vue', ...components.filter(name => name.endsWith('.vue')).map(name => 'components/' + name)]
}

test('all text inputs and textareas in Vue templates disable autocapitalize, autocorrect, and spellcheck', async () => {
  const files = await vueFiles()
  let checkedInputs = 0
  let checkedTextareas = 0

  function visit(node, filename) {
    if (node.type === 1 && (node.tag === 'input' || node.tag === 'textarea')) {
      const inputType = (staticAttr(node, 'type') ?? 'text').toLowerCase()
      if (node.tag === 'input' && NON_TEXT_TYPES.has(inputType)) {
        return
      }
      if (node.tag === 'input') checkedInputs++
      else checkedTextareas++

      const loc = `${filename}:${node.loc?.start?.line ?? '?'}`
      assert.equal(staticAttr(node, 'autocapitalize'), 'none', `${loc} missing autocapitalize="none"`)
      assert.equal(staticAttr(node, 'autocorrect'), 'off', `${loc} missing autocorrect="off"`)
      assert.equal(staticAttr(node, 'spellcheck'), 'false', `${loc} missing spellcheck="false"`)

      const autocomplete = staticAttr(node, 'autocomplete')
      if (node.tag === 'input' && inputType === 'password') {
        assert.ok(
          autocomplete === 'off' || autocomplete === 'new-password',
          `${loc} password input must have autocomplete="off" or "new-password"`,
        )
      } else {
        assert.equal(autocomplete, 'off', `${loc} missing autocomplete="off"`)
      }
    }
    for (const child of node.children ?? []) {
      visit(child, filename)
    }
  }

  for (const filename of files) {
    const source = await readFile(new URL(filename, src), 'utf8')
    const { descriptor } = parse(source, { filename })
    if (descriptor.template?.ast) {
      visit(descriptor.template.ast, filename)
    }
  }

  assert.ok(checkedInputs >= 20, `expected at least 20 text inputs, found ${checkedInputs}`)
  assert.ok(checkedTextareas >= 1, `expected at least 1 textarea, found ${checkedTextareas}`)
})

test('all CodeMirror EditorView components disable autocapitalize, autocorrect, autocomplete, and spellcheck', async () => {
  const files = await vueFiles()
  let editorCount = 0

  for (const filename of files) {
    const source = await readFile(new URL(filename, src), 'utf8')
    if (!source.includes('new EditorView')) continue
    editorCount++
    const match = source.match(/EditorView\.contentAttributes\.of\(\s*\{([\s\S]*?)\}\s*\)/)
    assert.ok(match, `${filename} uses EditorView without EditorView.contentAttributes.of(...)`)
    const attrsBlock = match[1]
    assert.match(attrsBlock, /autocapitalize\s*:\s*['"]none['"]/, `${filename} EditorView missing autocapitalize: 'none'`)
    assert.match(attrsBlock, /autocorrect\s*:\s*['"]off['"]/, `${filename} EditorView missing autocorrect: 'off'`)
    assert.match(attrsBlock, /autocomplete\s*:\s*['"]off['"]/, `${filename} EditorView missing autocomplete: 'off'`)
    assert.match(attrsBlock, /spellcheck\s*:\s*['"]false['"]/, `${filename} EditorView missing spellcheck: 'false'`)
  }

  assert.ok(editorCount >= 2, `expected at least 2 CodeMirror EditorView components, found ${editorCount}`)
})

test('style.css does not apply text-transform to inputs or editors', async () => {
  const css = await readFile(new URL('style.css', src), 'utf8')
  const stylesheet = postcss.parse(css)
  const hits = []
  stylesheet.walkDecls('text-transform', decl => {
    hits.push(`${decl.parent?.selector ?? 'unknown'}: ${decl.value}`)
  })
  assert.deepEqual(hits, [], `unexpected text-transform declarations: ${hits.join(', ')}`)
})

test('main.ts registers global focusin and MutationObserver guard for raw text inputs', async () => {
  const mainTs = await readFile(new URL('main.ts', src), 'utf8')
  assert.match(mainTs, /addEventListener\(\s*['"]focusin['"]/)
  assert.match(mainTs, /new MutationObserver/)
  assert.match(mainTs, /autocapitalize['"],\s*['"]none['"]/)
  assert.match(mainTs, /autocorrect['"],\s*['"]off['"]/)
  assert.match(mainTs, /spellcheck['"],\s*['"]false['"]/)
})
