// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, nextTick } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import ElementPlus from 'element-plus'

vi.mock('@wailsio/runtime', () => ({
  Clipboard: { SetText: vi.fn() },
  Events: { On: vi.fn(() => () => {}), Emit: vi.fn() },
}))

vi.mock('../../bindings/github.com/ys-ll/uniterm/app', () => ({
  IsPopoutSupported: vi.fn().mockResolvedValue(true),
  DisableSessionOutputLog: vi.fn().mockResolvedValue(undefined),
  RegisterSessionForPanel: vi.fn().mockResolvedValue(undefined),
  UnregisterSession: vi.fn().mockResolvedValue(undefined),
  SessionWrite: vi.fn().mockResolvedValue(undefined),
}))

vi.mock('../services/terminalRecorder', () => ({
  getSessionRecorder: vi.fn(() => ({ isRecording: () => false })),
  maybeWarnSensitive: vi.fn(),
}))

vi.mock('../services/terminalManager', () => ({
  getManagedTerminal: vi.fn(() => undefined),
}))

vi.mock('../services/webSftpBridge', () => ({
  isWebServerMode: vi.fn().mockResolvedValue(false),
}))

vi.mock('../i18n', () => ({
  t: (k: string) => k,
  useI18n: () => ({ t: (k: string) => k }),
}))

vi.mock('../stores/settingsStore', () => ({
  useSettingsStore: () => ({
    settings: {
      tabCloseButton: 'left',
      terminal: { showLineNumbers: false, showTimestamps: false },
      keyboard: {},
    },
  }),
}))

vi.mock('../composables/useOutputLog', () => ({
  useOutputLog: () => ({
    isOutputLogOn: { value: false },
    outputLogPath: { value: '' },
    refreshOutputLogState: vi.fn(),
    toggleOutputLog: vi.fn(),
    openLogDir: vi.fn(),
  }),
}))

vi.mock('../composables/useDuplicateSession', () => ({
  useDuplicateSession: () => ({
    duplicateSession: vi.fn(),
    duplicateChannel: vi.fn(),
  }),
}))

import TabItem from './TabItem.vue'
import { usePanelStore } from '../stores/panelStore'
import { useTabStore } from '../stores/tabStore'
import { cancelActiveTabPointerDrag, tabPointerDragState } from '../composables/useTabPointerDrag'

const mountedApps: ReturnType<typeof createApp>[] = []

afterEach(() => {
  cancelActiveTabPointerDrag()
  mountedApps.splice(0).forEach(a => a.unmount())
  document.body.innerHTML = ''
})

async function flushAsync() {
  for (let i = 0; i < 6; i++) {
    await Promise.resolve()
    await nextTick()
  }
}

function makePointerEvent(type: string, extra: Record<string, any> = {}): Event {
  const ev = new Event(type, { bubbles: true, cancelable: true }) as any
  ev.button = extra.button ?? 0
  ev.isPrimary = extra.isPrimary ?? true
  ev.pointerId = extra.pointerId ?? 1
  ev.clientX = extra.clientX ?? 0
  ev.clientY = extra.clientY ?? 0
  ev.screenX = extra.screenX ?? 0
  ev.screenY = extra.screenY ?? 0
  return ev
}

describe('TabItem pointer-driven tear-off (Wayland/GTK4 compatible)', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    const tabs = useTabStore()
    tabs.tabs.splice(0)
    const panels = usePanelStore()
    for (const id of [...panels.panels.keys()]) panels.detachPanel(id)
    Object.defineProperty(window, 'innerWidth', { value: 1200, configurable: true })
    Object.defineProperty(window, 'innerHeight', { value: 800, configurable: true })
    Object.defineProperty(window, 'matchMedia', {
      value: () => ({ matches: false, addEventListener: () => {}, removeEventListener: () => {} }),
      configurable: true,
    })
    ;(document as any).elementsFromPoint = vi.fn(() => [])
  })

  it('pops out terminal tab immediately when pointer moves outside viewport without waiting for pointerup', async () => {
    const panels = usePanelStore()
    const tabs = useTabStore()
    const panel = panels.createPanel(null, 'ssh')
    panels.bindSession(panel.id, 'sess-ptr-1')
    const tab = tabs.createTerminalTab('prod-ssh', panel.id)

    const root = document.createElement('div')
    document.body.appendChild(root)
    const app = createApp(TabItem, { tab, isActive: true })
    mountedApps.push(app)
    app.use(createPinia())
    setActivePinia(app.config.globalProperties.$pinia)
    app.use(ElementPlus)
    app.mount(root)
    await flushAsync()

    const onPopout = vi.fn()
    window.addEventListener('app:popout-tab', onPopout)

    const el = root.querySelector('.tab-item') as HTMLElement
    const setCaptureSpy = vi.fn()
    ;(el as any).setPointerCapture = setCaptureSpy
    el.dispatchEvent(makePointerEvent('pointerdown', { clientX: 120, clientY: 16, screenX: 1200, screenY: 100 }))
    window.dispatchEvent(makePointerEvent('pointermove', { clientX: 120, clientY: -28, screenX: 1500, screenY: 300 }))
    await nextTick()
    expect(setCaptureSpy).not.toHaveBeenCalled()

    // Instant popout fires on leaving viewport, cleans up ghost, and trailing pointerup does not double-fire
    expect(onPopout).toHaveBeenCalledTimes(1)
    expect(tabPointerDragState.active).toBe(false)
    expect(document.body.querySelector('.tab-pointer-drag-ghost')).toBeNull()

    window.dispatchEvent(makePointerEvent('pointerup', { clientX: 120, clientY: -28, screenX: 1500, screenY: 300 }))
    await nextTick()

    window.removeEventListener('app:popout-tab', onPopout)
    expect(onPopout).toHaveBeenCalledTimes(1)
    expect((onPopout.mock.calls[0][0] as CustomEvent).detail).toEqual({
      tabId: tab.id,
      hasPosition: true,
      x: 1320,
      y: 276,
    })
  })

  it('pops out workspace tab when dragged downward with no drop target (works even when maximized)', async () => {
    const panels = usePanelStore()
    const tabs = useTabStore()
    const p1 = panels.createPanel(null, 'ssh')
    const p2 = panels.createPanel(null, 'ssh')
    panels.bindSession(p1.id, 'sess-ws-1')
    panels.bindSession(p2.id, 'sess-ws-2')
    const wsTab = tabs.createWorkspaceTab('ws-split', [p1.id, p2.id], {
      root: {
        type: 'split',
        direction: 'horizontal',
        sizes: [50, 50],
        children: [
          { type: 'leaf', panelId: p1.id },
          { type: 'leaf', panelId: p2.id },
        ],
      },
    })

    const root = document.createElement('div')
    document.body.appendChild(root)
    const app = createApp(TabItem, { tab: wsTab, isActive: true })
    mountedApps.push(app)
    app.use(createPinia())
    setActivePinia(app.config.globalProperties.$pinia)
    app.use(ElementPlus)
    app.mount(root)
    await flushAsync()

    const onPopout = vi.fn()
    window.addEventListener('app:popout-tab', onPopout)

    const el = root.querySelector('.tab-item') as HTMLElement
    el.dispatchEvent(makePointerEvent('pointerdown', { clientX: 200, clientY: 16, screenX: 400, screenY: 40 }))
    window.dispatchEvent(makePointerEvent('pointermove', { clientX: 200, clientY: 160, screenX: 400, screenY: 184 }))
    await nextTick()

    expect(tabPointerDragState.popoutReady).toBe(true)
    expect(el.classList.contains('dragging-outside')).toBe(true)
    const ghost = document.body.querySelector('.tab-pointer-drag-ghost') as HTMLElement | null
    expect(ghost).not.toBeNull()
    expect(ghost?.textContent).toContain('tab.popoutWindow')

    window.dispatchEvent(makePointerEvent('pointerup', { clientX: 200, clientY: 160, screenX: 400, screenY: 184 }))
    window.removeEventListener('app:popout-tab', onPopout)

    expect(document.body.querySelector('.tab-pointer-drag-ghost')).toBeNull()
    expect(onPopout).toHaveBeenCalledTimes(1)
    expect((onPopout.mock.calls[0][0] as CustomEvent).detail).toEqual({
      tabId: wsTab.id,
      hasPosition: true,
      x: 220,
      y: 160,
    })
  })

  it('handles normal clicks, in-bar tab reordering, and Escape cancellation without popping out', async () => {
    const panels = usePanelStore()
    const tabs = useTabStore()
    const p1 = panels.createPanel(null, 'ssh')
    const p2 = panels.createPanel(null, 'ssh')
    panels.bindSession(p1.id, 'sess-a')
    panels.bindSession(p2.id, 'sess-b')
    const t1 = tabs.createTerminalTab('tab-a', p1.id)
    const t2 = tabs.createTerminalTab('tab-b', p2.id)

    const root = document.createElement('div')
    document.body.appendChild(root)
    const app = createApp(TabItem, { tab: t1, isActive: true })
    mountedApps.push(app)
    app.use(createPinia())
    setActivePinia(app.config.globalProperties.$pinia)
    const tStore = useTabStore()
    app.use(ElementPlus)
    app.mount(root)
    await flushAsync()

    const onPopout = vi.fn()
    window.addEventListener('app:popout-tab', onPopout)

    const el = root.querySelector('.tab-item') as HTMLElement

    // 1. Normal click (< 6px threshold)
    el.dispatchEvent(makePointerEvent('pointerdown', { clientX: 50, clientY: 16 }))
    window.dispatchEvent(makePointerEvent('pointermove', { clientX: 52, clientY: 17 }))
    expect(tabPointerDragState.active).toBe(false)
    window.dispatchEvent(makePointerEvent('pointerup', { clientX: 52, clientY: 17 }))
    expect(onPopout).not.toHaveBeenCalled()

    // 2. Dragging over another tab in .tabs-list reorders tabs instead of popping out
    const targetTabEl = document.createElement('div')
    targetTabEl.className = 'tab-item'
    targetTabEl.dataset.tabId = t2.id
    targetTabEl.getBoundingClientRect = () => ({ left: 100, right: 200, width: 100, top: 0, bottom: 28, height: 28 } as DOMRect)
    ;(document as any).elementsFromPoint = vi.fn(() => [targetTabEl])

    el.dispatchEvent(makePointerEvent('pointerdown', { clientX: 50, clientY: 16 }))
    window.dispatchEvent(makePointerEvent('pointermove', { clientX: 180, clientY: 16 }))
    expect(tabPointerDragState.hoverTabIndex).toBe(1)
    expect(tabPointerDragState.hoverInsertAfter).toBe(true)
    expect(tabPointerDragState.popoutReady).toBe(false)
    window.dispatchEvent(makePointerEvent('pointerup', { clientX: 180, clientY: 16 }))

    expect(onPopout).not.toHaveBeenCalled()
    expect(tStore.tabs.map(t => t.id)).toEqual([t2.id, t1.id])

    // 3. Escape cancels downward tear-off drag without popping out
    ;(document as any).elementsFromPoint = vi.fn(() => [])
    el.dispatchEvent(makePointerEvent('pointerdown', { clientX: 160, clientY: 16 }))
    window.dispatchEvent(makePointerEvent('pointermove', { clientX: 160, clientY: 160 }))
    expect(tabPointerDragState.popoutReady).toBe(true)
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    expect(tabPointerDragState.active).toBe(false)
    window.dispatchEvent(makePointerEvent('pointerup', { clientX: 160, clientY: 160 }))
    expect(onPopout).not.toHaveBeenCalled()

    window.removeEventListener('app:popout-tab', onPopout)
  })

  it('survives child textarea blur on pointerdown, cancels on window blur, and split-merges across a start tab neighbor', async () => {
    const panels = usePanelStore()
    const tabs = useTabStore()
    const startTab = tabs.createStartTab()
    const p1 = panels.createPanel(null, 'ssh')
    const p2 = panels.createPanel(null, 'ssh')
    panels.bindSession(p1.id, 'sess-term-1')
    panels.bindSession(p2.id, 'sess-term-2')
    const activeTerm = tabs.createTerminalTab('term-active', p1.id)
    const rightTerm = tabs.createTerminalTab('term-right', p2.id)
    tabs.setActiveTab(activeTerm.id)
    expect(tabs.tabs.map(t => t.id)).toEqual([startTab.id, activeTerm.id, rightTerm.id])

    const fakeXtermTextarea = document.createElement('textarea')
    fakeXtermTextarea.className = 'xterm-helper-textarea'
    document.body.appendChild(fakeXtermTextarea)
    fakeXtermTextarea.focus()

    const root = document.createElement('div')
    document.body.appendChild(root)
    const app = createApp(TabItem, { tab: activeTerm, isActive: true })
    mountedApps.push(app)
    app.use(createPinia())
    setActivePinia(app.config.globalProperties.$pinia)
    const tStore = useTabStore()
    app.use(ElementPlus)
    app.mount(root)
    await flushAsync()

    const onPopout = vi.fn()
    window.addEventListener('app:popout-tab', onPopout)

    const el = root.querySelector('.tab-item') as HTMLElement

    // 1. Child textarea non-bubbling blur on pointerdown must NOT cancel the drag; window blur MUST cancel.
    el.dispatchEvent(makePointerEvent('pointerdown', { clientX: 200, clientY: 16 }))
    fakeXtermTextarea.dispatchEvent(new FocusEvent('blur', { bubbles: false }))
    window.dispatchEvent(makePointerEvent('pointermove', { clientX: 200, clientY: 160, screenX: 900, screenY: 260 }))
    expect(tabPointerDragState.active).toBe(true)
    expect(tabPointerDragState.popoutReady).toBe(true)

    // Real window blur while inside cancels drag cleanly
    window.dispatchEvent(new FocusEvent('blur', { bubbles: false }))
    expect(tabPointerDragState.active).toBe(false)
    window.dispatchEvent(makePointerEvent('pointerup', { clientX: 200, clientY: 160 }))
    expect(onPopout).not.toHaveBeenCalled()

    // 2. Dragging active terminal tab onto content switches past Start tab to right terminal neighbor and merges into workspace.
    const ownContentEl = document.createElement('div')
    ownContentEl.className = 'terminal-tab-content'
    ownContentEl.dataset.terminalTabId = activeTerm.id
    ownContentEl.getBoundingClientRect = () => ({ left: 0, right: 1000, width: 1000, top: 40, bottom: 760, height: 720 } as DOMRect)

    const rightContentEl = document.createElement('div')
    rightContentEl.className = 'terminal-tab-content'
    rightContentEl.dataset.terminalTabId = rightTerm.id
    rightContentEl.getBoundingClientRect = () => ({ left: 0, right: 1000, width: 1000, top: 40, bottom: 760, height: 720 } as DOMRect)

    ;(document as any).elementsFromPoint = vi.fn(() => [
      tStore.activeTabId === rightTerm.id ? rightContentEl : ownContentEl,
    ])

    const mergeSpy = vi.spyOn(tStore, 'mergeToWorkspace')

    el.dispatchEvent(makePointerEvent('pointerdown', { clientX: 200, clientY: 16 }))
    fakeXtermTextarea.dispatchEvent(new FocusEvent('blur', { bubbles: false }))
    // First move hits own terminal content -> switches active tab to rightTerm (skipping startTab)
    window.dispatchEvent(makePointerEvent('pointermove', { clientX: 850, clientY: 300 }))
    expect(tStore.activeTabId).toBe(rightTerm.id)
    expect(tabPointerDragState.popoutReady).toBe(false)

    // Second move hits rightTerm content on the right half -> shows right split indicator
    window.dispatchEvent(makePointerEvent('pointermove', { clientX: 860, clientY: 300 }))
    expect(tabPointerDragState.hoverTerminalTabId).toBe(rightTerm.id)
    expect(tabPointerDragState.hoverTerminalDropPos).toBe('right')
    expect(tabPointerDragState.popoutReady).toBe(false)

    window.dispatchEvent(makePointerEvent('pointerup', { clientX: 860, clientY: 300 }))
    await nextTick()

    window.removeEventListener('app:popout-tab', onPopout)
    expect(onPopout).not.toHaveBeenCalled()
    expect(mergeSpy).toHaveBeenCalledWith(activeTerm.id, rightTerm.id, 'horizontal', false)
  })

  it('pops out immediately on Wayland mouseleave or mouseout(null), supports top-edge pull, and skips popout on Escape/reorder', async () => {
    const panels = usePanelStore()
    const tabs = useTabStore()
    const p1 = panels.createPanel(null, 'ssh')
    const p2 = panels.createPanel(null, 'ssh')
    panels.bindSession(p1.id, 'sess-edge-1')
    panels.bindSession(p2.id, 'sess-edge-2')
    const t1 = tabs.createTerminalTab('edge-tab-1', p1.id)
    const t2 = tabs.createTerminalTab('edge-tab-2', p2.id)

    const root = document.createElement('div')
    document.body.appendChild(root)
    const app = createApp(TabItem, { tab: t1, isActive: true })
    mountedApps.push(app)
    app.use(createPinia())
    setActivePinia(app.config.globalProperties.$pinia)
    const tStore = useTabStore()
    app.use(ElementPlus)
    app.mount(root)
    await flushAsync()

    const el = root.querySelector('.tab-item') as HTMLElement
    const tabsListEl = document.createElement('div')
    tabsListEl.className = 'tabs-list'
    const otherTabEl = document.createElement('div')
    otherTabEl.className = 'tab-item'
    otherTabEl.dataset.tabId = t2.id
    otherTabEl.getBoundingClientRect = () => ({ left: 180, right: 320, width: 140, top: 0, bottom: 28, height: 28 } as DOMRect)

    // 1. Top edge pull inside window (clientY: 1, startY: 16) over .tabs-list arms popoutReady and pops out on pointerup
    ;(document as any).elementsFromPoint = vi.fn(() => [tabsListEl])
    const onPopoutTop = vi.fn()
    window.addEventListener('app:popout-tab', onPopoutTop)
    el.dispatchEvent(makePointerEvent('pointerdown', { clientX: 80, clientY: 16, screenX: 500, screenY: 40 }))
    window.dispatchEvent(makePointerEvent('pointermove', { clientX: 80, clientY: 1, screenX: 500, screenY: 25 }))
    expect(tabPointerDragState.hoverTabsContainer).toBe(false)
    expect(tabPointerDragState.popoutReady).toBe(true)
    window.dispatchEvent(makePointerEvent('pointerup', { clientX: 80, clientY: 1, screenX: 500, screenY: 25 }))
    window.removeEventListener('app:popout-tab', onPopoutTop)
    expect(onPopoutTop).toHaveBeenCalledTimes(1)

    // 2. Wayland instant exit: document mouseleave immediately pops out ONCE without waiting for pointerup; trailing pointercancel/pointerup is a no-op
    ;(document as any).elementsFromPoint = vi.fn(() => [tabsListEl])
    const onPopoutMouseLeave = vi.fn()
    window.addEventListener('app:popout-tab', onPopoutMouseLeave)
    el.dispatchEvent(makePointerEvent('pointerdown', { clientX: 80, clientY: 16, screenX: 500, screenY: 40 }))
    window.dispatchEvent(makePointerEvent('pointermove', { clientX: 120, clientY: 16, screenX: 1600, screenY: 250 }))
    document.dispatchEvent(new MouseEvent('mouseleave', { bubbles: false }))
    expect(tabPointerDragState.active).toBe(false)
    expect(onPopoutMouseLeave).toHaveBeenCalledTimes(1)
    window.dispatchEvent(makePointerEvent('pointercancel', { clientX: 120, clientY: 16, screenX: 1600, screenY: 250 }))
    window.dispatchEvent(makePointerEvent('pointerup', { clientX: 120, clientY: 16, screenX: 1600, screenY: 250 }))
    window.removeEventListener('app:popout-tab', onPopoutMouseLeave)
    expect(onPopoutMouseLeave).toHaveBeenCalledTimes(1)
    expect((onPopoutMouseLeave.mock.calls[0][0] as CustomEvent).detail).toEqual({
      tabId: t1.id,
      hasPosition: true,
      x: 1420,
      y: 226,
    })

    // 3. Window mouseout(relatedTarget: null) immediately pops out ONCE
    ;(document as any).elementsFromPoint = vi.fn(() => [tabsListEl])
    const onPopoutMouseOut = vi.fn()
    window.addEventListener('app:popout-tab', onPopoutMouseOut)
    el.dispatchEvent(makePointerEvent('pointerdown', { clientX: 100, clientY: 16, screenX: 400, screenY: 40 }))
    window.dispatchEvent(makePointerEvent('pointermove', { clientX: 120, clientY: 16, screenX: 1500, screenY: 120 }))
    window.dispatchEvent(new MouseEvent('mouseout', { bubbles: true, relatedTarget: null }))
    expect(tabPointerDragState.active).toBe(false)
    expect(onPopoutMouseOut).toHaveBeenCalledTimes(1)
    window.dispatchEvent(makePointerEvent('pointerup', { clientX: 250, clientY: 12, screenX: 1500, screenY: 120 }))
    window.removeEventListener('app:popout-tab', onPopoutMouseOut)
    expect(onPopoutMouseOut).toHaveBeenCalledTimes(1)

    // 4. Dragging top-edge back onto another tab inside window reorders cleanly without popping out
    ;(document as any).elementsFromPoint = vi.fn(() => [otherTabEl, tabsListEl])
    const onPopoutReorder = vi.fn()
    window.addEventListener('app:popout-tab', onPopoutReorder)
    el.dispatchEvent(makePointerEvent('pointerdown', { clientX: 80, clientY: 16 }))
    window.dispatchEvent(makePointerEvent('pointermove', { clientX: 80, clientY: 1 }))
    expect(tabPointerDragState.popoutReady).toBe(true)
    window.dispatchEvent(makePointerEvent('pointermove', { clientX: 300, clientY: 16 }))
    expect(tabPointerDragState.popoutReady).toBe(false)
    expect(tabPointerDragState.hoverTabIndex).toBe(1)
    window.dispatchEvent(makePointerEvent('pointerup', { clientX: 300, clientY: 16 }))
    window.removeEventListener('app:popout-tab', onPopoutReorder)
    expect(onPopoutReorder).not.toHaveBeenCalled()
    expect(tStore.tabs.map(t => t.id)).toEqual([t2.id, t1.id])

    // 5. Escape cancels before leaving and subsequent mouseleave/pointercancel does NOT pop out
    ;(document as any).elementsFromPoint = vi.fn(() => [])
    const onPopoutEscape = vi.fn()
    window.addEventListener('app:popout-tab', onPopoutEscape)
    el.dispatchEvent(makePointerEvent('pointerdown', { clientX: 250, clientY: 16 }))
    window.dispatchEvent(makePointerEvent('pointermove', { clientX: 260, clientY: 16 }))
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    document.dispatchEvent(new MouseEvent('mouseleave', { bubbles: false }))
    window.dispatchEvent(makePointerEvent('pointercancel', { clientX: 260, clientY: 16 }))
    window.removeEventListener('app:popout-tab', onPopoutEscape)
    expect(onPopoutEscape).not.toHaveBeenCalled()
  })
})
