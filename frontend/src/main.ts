import { createApp } from 'vue'
import App from './App.vue'
import './style.css'

const NON_TEXT_INPUT_TYPES = new Set(['checkbox', 'radio', 'button', 'submit', 'reset', 'file'])

function isEditableTarget(el: Element): el is HTMLElement {
  if (el instanceof HTMLInputElement) {
    return !NON_TEXT_INPUT_TYPES.has((el.type || 'text').toLowerCase())
  }
  if (el instanceof HTMLTextAreaElement) {
    return true
  }
  if (el instanceof HTMLElement) {
    const editable = el.getAttribute('contenteditable')
    return editable !== null && editable.toLowerCase() !== 'false'
  }
  return false
}

function enforceRawTextInput(el: Element): void {
  if (!isEditableTarget(el)) return
  if (el.getAttribute('autocapitalize') !== 'none') el.setAttribute('autocapitalize', 'none')
  if (el.getAttribute('autocorrect') !== 'off') el.setAttribute('autocorrect', 'off')
  if (el.getAttribute('spellcheck') !== 'false') el.setAttribute('spellcheck', 'false')
  if ('spellcheck' in el) el.spellcheck = false
  if (el instanceof HTMLInputElement && el.type.toLowerCase() === 'password') {
    if (el.getAttribute('autocomplete') !== 'new-password') {
      el.setAttribute('autocomplete', 'new-password')
    }
  } else if (el.getAttribute('autocomplete') !== 'off') {
    el.setAttribute('autocomplete', 'off')
  }
}

function sanitizeTree(root: ParentNode): void {
  if (root instanceof Element) {
    enforceRawTextInput(root)
  }
  const targets = root.querySelectorAll('input, textarea, [contenteditable]')
  for (let i = 0; i < targets.length; i++) {
    enforceRawTextInput(targets[i])
  }
}

function installMacWebViewInputGuard(): void {
  sanitizeTree(document)

  document.addEventListener(
    'focusin',
    event => {
      if (event.target instanceof Element) {
        enforceRawTextInput(event.target)
      }
    },
    true,
  )

  const observer = new MutationObserver(mutations => {
    for (const mutation of mutations) {
      for (let i = 0; i < mutation.addedNodes.length; i++) {
        const node = mutation.addedNodes[i]
        if (node instanceof Element) {
          sanitizeTree(node)
        }
      }
    }
  })

  if (document.documentElement) {
    observer.observe(document.documentElement, { childList: true, subtree: true })
  }
}

installMacWebViewInputGuard()
createApp(App).mount('#app')
