import { nextTick, reactive } from 'vue'
import type { useTabStore } from '../stores/tabStore'
import type { usePanelStore } from '../stores/panelStore'
import { computePopoutPosition, shouldPointerDragPopout } from '../utils/popoutUtils'

export type DropQuadrant = 'left' | 'right' | 'top' | 'bottom'

export interface TabPointerDragState {
  active: boolean
  tabId: string | null
  tabType: string | null
  canPopout: boolean
  popoutReady: boolean
  hoverTabIndex: number | null
  hoverInsertAfter: boolean
  hoverTabsContainer: boolean
  hoverTerminalTabId: string | null
  hoverTerminalDropPos: DropQuadrant | null
  hoverPanelId: string | null
  hoverPanelWorkspaceTabId: string | null
  hoverPanelDropPos: DropQuadrant | null
  hoverEmptyWorkspaceId: string | null
}

export interface StartTabPointerDragOptions {
  tabId: string
  tabType: string
  tabName: string
  canPopout: boolean
  popoutLabel: string
  sourceEl: HTMLElement
  tabStore: ReturnType<typeof useTabStore>
  panelStore: ReturnType<typeof usePanelStore>
}

export const tabPointerDragState = reactive<TabPointerDragState>({
  active: false,
  tabId: null,
  tabType: null,
  canPopout: false,
  popoutReady: false,
  hoverTabIndex: null,
  hoverInsertAfter: false,
  hoverTabsContainer: false,
  hoverTerminalTabId: null,
  hoverTerminalDropPos: null,
  hoverPanelId: null,
  hoverPanelWorkspaceTabId: null,
  hoverPanelDropPos: null,
  hoverEmptyWorkspaceId: null,
})

let activeCancelFn: (() => void) | null = null

export function cancelActiveTabPointerDrag() {
  activeCancelFn?.()
}

function resetHoverTargets() {
  tabPointerDragState.hoverTabIndex = null
  tabPointerDragState.hoverInsertAfter = false
  tabPointerDragState.hoverTabsContainer = false
  tabPointerDragState.hoverTerminalTabId = null
  tabPointerDragState.hoverTerminalDropPos = null
  tabPointerDragState.hoverPanelId = null
  tabPointerDragState.hoverPanelWorkspaceTabId = null
  tabPointerDragState.hoverPanelDropPos = null
  tabPointerDragState.hoverEmptyWorkspaceId = null
}

function resetDragState() {
  tabPointerDragState.active = false
  tabPointerDragState.tabId = null
  tabPointerDragState.tabType = null
  tabPointerDragState.canPopout = false
  tabPointerDragState.popoutReady = false
  resetHoverTargets()
}

function computeQuadrant(clientX: number, clientY: number, rect: DOMRect): DropQuadrant {
  const w = Math.max(1, rect.width)
  const h = Math.max(1, rect.height)
  const xRatio = (clientX - rect.left) / w
  const yRatio = (clientY - rect.top) / h
  if (Math.abs(xRatio - 0.5) >= Math.abs(yRatio - 0.5)) {
    return xRatio < 0.5 ? 'left' : 'right'
  }
  return yRatio < 0.5 ? 'top' : 'bottom'
}

function createGhostElement(tabName: string, popoutLabel: string): {
  root: HTMLDivElement
  badge: HTMLSpanElement
} {
  const root = document.createElement('div')
  root.className = 'tab-pointer-drag-ghost'
  root.style.cssText = [
    'position: fixed',
    'left: 0',
    'top: 0',
    'z-index: 99999',
    'pointer-events: none',
    'display: inline-flex',
    'align-items: center',
    'gap: 0.5rem',
    'padding: 0.3125rem 0.75rem',
    'background: var(--bg-surface)',
    'border: 1px solid var(--border-subtle)',
    'border-radius: var(--radius-sm)',
    'color: var(--text-primary)',
    'font-size: 0.75rem',
    'font-family: var(--font-ui)',
    'box-shadow: var(--shadow-md)',
    'white-space: nowrap',
    'max-width: 18rem',
  ].join(';')

  const label = document.createElement('span')
  label.textContent = tabName
  label.style.cssText = 'overflow: hidden; text-overflow: ellipsis; white-space: nowrap;'
  root.appendChild(label)

  const badge = document.createElement('span')
  badge.textContent = popoutLabel
  badge.style.cssText = [
    'display: none',
    'padding: 0.0625rem 0.375rem',
    'border-radius: var(--radius-sm)',
    'background: var(--accent-subtle)',
    'color: var(--accent)',
    'font-size: 0.6875rem',
    'font-weight: 600',
    'flex-shrink: 0',
  ].join(';')
  root.appendChild(badge)

  return { root, badge }
}

/** Starts a pointer-capture drag gesture on a tab item with 6px activation threshold,
 *  supporting in-bar reorder, workspace split/merge, and reliable OS popout on Linux Wayland. */
export function startTabPointerDrag(e: PointerEvent, opts: StartTabPointerDragOptions) {
  if (e.button !== 0 || e.isPrimary === false) return
  const target = e.target as Element | null
  if (target && typeof target.closest === 'function' && target.closest('.tab-close, input, .conn-context-menu, .menu-submenu')) return

  cancelActiveTabPointerDrag()

  const startX = e.clientX || 0
  const startY = e.clientY || 0
  const pointerId = e.pointerId
  const originalActiveTabId = opts.tabStore.activeTabId
  const prevUserSelect = document.body.style.userSelect

  let started = false
  let sawButtonsDown = (e.buttons ?? 0) > 0
  let pointerLeftWindow = false
  let escaped = false
  let switchedAdjacent = false
  let lastClientX = startX
  let lastClientY = startY
  let lastScreenX = e.screenX || 0
  let lastScreenY = e.screenY || 0
  let ghost: { root: HTMLDivElement; badge: HTMLSpanElement } | null = null

  function updateGhost(clientX: number, clientY: number, popoutReady: boolean) {
    if (!ghost) return
    const clampedX = Math.max(8, Math.min(window.innerWidth - 180, clientX + 12))
    const clampedY = Math.max(8, Math.min(window.innerHeight - 40, clientY + 12))
    ghost.root.style.transform = `translate3d(${Math.round(clampedX)}px, ${Math.round(clampedY)}px, 0)`
    ghost.root.style.borderColor = popoutReady ? 'var(--accent)' : 'var(--border-subtle)'
    ghost.badge.style.display = popoutReady ? 'inline-flex' : 'none'
  }

  function updateHitTarget(clientX: number, clientY: number): { hasDropTarget: boolean; justSwitchedAdjacent: boolean } {
    resetHoverTargets()

    const insideViewport =
      clientX >= 0 &&
      clientY >= 0 &&
      clientX <= window.innerWidth &&
      clientY <= window.innerHeight

    if (!insideViewport || typeof document.elementsFromPoint !== 'function') {
      return { hasDropTarget: false, justSwitchedAdjacent: false }
    }

    const elements = document.elementsFromPoint(clientX, clientY) as HTMLElement[]
    const tabEl = elements.find(el => el.classList?.contains('tab-item') && el.dataset?.tabId)
    if (tabEl) {
      const targetId = tabEl.dataset.tabId!
      const idx = opts.tabStore.tabs.findIndex(t => t.id === targetId)
      if (idx !== -1) {
        const rect = tabEl.getBoundingClientRect()
        tabPointerDragState.hoverTabIndex = idx
        tabPointerDragState.hoverInsertAfter = clientX >= rect.left + rect.width / 2
        return { hasDropTarget: true, justSwitchedAdjacent: false }
      }
    }

    if (elements.some(el => el.classList?.contains('tabs-list'))) {
      tabPointerDragState.hoverTabsContainer = true
      return { hasDropTarget: true, justSwitchedAdjacent: false }
    }

    if (opts.tabType === 'terminal') {
      const termEl = elements.find(el => el.classList?.contains('terminal-tab-content') && el.dataset?.terminalTabId)
      if (termEl && termEl.dataset.mcpSession !== '1') {
        const targetTabId = termEl.dataset.terminalTabId!
        if (targetTabId === opts.tabId) {
          const tabs = opts.tabStore.tabs
          const fromIdx = tabs.findIndex(t => t.id === opts.tabId)
          const mergeableNeighbors = fromIdx >= 0
            ? [tabs[fromIdx - 1], tabs[fromIdx + 1]].filter(
                (t): t is NonNullable<typeof t> => !!t && (t.type === 'terminal' || t.type === 'workspace'),
              )
            : []
          const adj = mergeableNeighbors[0]
          if (adj && opts.tabStore.activeTabId !== adj.id) {
            opts.tabStore.setActiveTab(adj.id)
            switchedAdjacent = true
            return { hasDropTarget: true, justSwitchedAdjacent: true }
          }
          return { hasDropTarget: false, justSwitchedAdjacent: false }
        }
        tabPointerDragState.hoverTerminalTabId = targetTabId
        tabPointerDragState.hoverTerminalDropPos = computeQuadrant(clientX, clientY, termEl.getBoundingClientRect())
        return { hasDropTarget: true, justSwitchedAdjacent: false }
      }

      const panelEl = elements.find(
        el => el.classList?.contains('panel-wrapper') && el.dataset?.panelId && el.dataset?.workspaceTabId,
      )
      if (panelEl) {
        tabPointerDragState.hoverPanelId = panelEl.dataset.panelId!
        tabPointerDragState.hoverPanelWorkspaceTabId = panelEl.dataset.workspaceTabId!
        tabPointerDragState.hoverPanelDropPos = computeQuadrant(clientX, clientY, panelEl.getBoundingClientRect())
        return { hasDropTarget: true, justSwitchedAdjacent: false }
      }

      const emptyWsEl = elements.find(el => el.classList?.contains('ws-empty') && el.dataset?.workspaceTabId)
      if (emptyWsEl) {
        tabPointerDragState.hoverEmptyWorkspaceId = emptyWsEl.dataset.workspaceTabId!
        return { hasDropTarget: true, justSwitchedAdjacent: false }
      }
    }

    return { hasDropTarget: false, justSwitchedAdjacent: false }
  }

  function restoreSwitchedTab() {
    if (!switchedAdjacent || !originalActiveTabId) return
    if (opts.tabStore.tabs.some(t => t.id === originalActiveTabId)) {
      opts.tabStore.setActiveTab(originalActiveTabId)
    }
  }

  function cleanup() {
    window.removeEventListener('pointermove', onPointerMove, true)
    window.removeEventListener('pointerup', onPointerUp, true)
    window.removeEventListener('mouseup', onMouseUp, true)
    window.removeEventListener('pointercancel', onPointerCancel, true)
    window.removeEventListener('pointerout', onWindowPointerOut, true)
    window.removeEventListener('mouseout', onWindowPointerOut, true)
    window.removeEventListener('keydown', onKeyDown, true)
    window.removeEventListener('blur', onWindowBlur, false)
    document.removeEventListener('mouseleave', onDocumentLeave)
    document.documentElement?.removeEventListener('pointerleave', onDocumentLeave)
    if (activeCancelFn === onCancel) {
      activeCancelFn = null
    }
    if (started) {
      ghost?.root.remove()
      ghost = null
      document.body.style.userSelect = prevUserSelect
      opts.tabStore.setDraggingTabId(null)
    }
    resetDragState()
  }

  function suppressTrailingClick() {
    const stopClick = (clickEv: Event) => {
      clickEv.stopImmediatePropagation()
      clickEv.preventDefault()
    }
    window.addEventListener('click', stopClick, { capture: true, once: true })
    window.setTimeout(() => window.removeEventListener('click', stopClick, true), 50)
  }

  function triggerPopout(sx: number, sy: number) {
    const pos = computePopoutPosition(sx, sy)
    window.dispatchEvent(new CustomEvent('app:popout-tab', {
      detail: { tabId: opts.tabId, ...pos },
    }))
  }

  function popoutNow(screenX: number, screenY: number) {
    const sx = screenX || lastScreenX
    const sy = screenY || lastScreenY
    suppressTrailingClick()
    cleanup()
    if (opts.tabStore.tabs.some(t => t.id === opts.tabId)) {
      triggerPopout(sx, sy)
    }
  }

  function isAtOuterEdge(clientX: number, clientY: number, dist: number): boolean {
    if (clientX < 0 || clientY < 0 || clientX > window.innerWidth || clientY > window.innerHeight) {
      return true
    }
    if (dist >= 24 && (clientX <= 3 || clientX >= window.innerWidth - 3 || clientY >= window.innerHeight - 3)) {
      return true
    }
    return clientY <= 2 && startY - clientY >= 10
  }

  function evaluateTarget(
    clientX: number,
    clientY: number,
    dist: number,
    allowResetLeftWindow: boolean,
  ): { hasDropTarget: boolean; popoutReady: boolean } {
    lastClientX = clientX
    lastClientY = clientY
    if (
      allowResetLeftWindow &&
      clientX > 4 &&
      clientY > 4 &&
      clientX < window.innerWidth - 4 &&
      clientY < window.innerHeight - 4
    ) {
      pointerLeftWindow = false
    }

    let hasDropTarget = false
    if (opts.canPopout && (pointerLeftWindow || isAtOuterEdge(clientX, clientY, dist))) {
      resetHoverTargets()
    } else {
      hasDropTarget = updateHitTarget(clientX, clientY).hasDropTarget
    }

    const popoutReady = shouldPointerDragPopout({
      canPopout: opts.canPopout,
      hasDropTarget,
      clientX,
      clientY,
      innerWidth: window.innerWidth,
      innerHeight: window.innerHeight,
      movedDistance: dist,
      leftWindow: pointerLeftWindow,
      startY,
    })
    return { hasDropTarget, popoutReady }
  }

  function onDocumentLeave(ev?: PointerEvent | MouseEvent) {
    if (!started || escaped) return
    pointerLeftWindow = true
    if (!opts.canPopout) {
      resetHoverTargets()
      tabPointerDragState.popoutReady = false
      updateGhost(lastClientX, lastClientY, false)
      return
    }
    popoutNow(ev?.screenX || lastScreenX, ev?.screenY || lastScreenY)
  }

  function onWindowPointerOut(ev: PointerEvent | MouseEvent) {
    if (ev.relatedTarget !== null) return
    onDocumentLeave(ev)
  }

  function onCancel() {
    const wasStarted = started
    cleanup()
    if (wasStarted) {
      restoreSwitchedTab()
    }
  }

  function onPointerCancel(ev: PointerEvent) {
    if (pointerId !== undefined && ev.pointerId !== undefined && ev.pointerId !== pointerId) return
    const wasStarted = started
    const shouldPopout =
      wasStarted &&
      !escaped &&
      opts.canPopout &&
      (pointerLeftWindow || tabPointerDragState.popoutReady)
    if (shouldPopout) {
      popoutNow(ev.screenX || lastScreenX, ev.screenY || lastScreenY)
      return
    }

    cleanup()
    if (wasStarted) {
      restoreSwitchedTab()
    }
  }

  function onWindowBlur(ev: FocusEvent) {
    if (typeof Node !== 'undefined' && ev.target instanceof Node) return
    const wasStarted = started
    const shouldPopout = wasStarted && !escaped && opts.canPopout && pointerLeftWindow
    if (shouldPopout) {
      popoutNow(lastScreenX, lastScreenY)
      return
    }
    onCancel()
  }

  function onKeyDown(ev: KeyboardEvent) {
    if (ev.key === 'Escape') {
      ev.preventDefault()
      escaped = true
      onCancel()
    }
  }

  function finishRelease(clientX: number, clientY: number, screenX: number, screenY: number) {
    const dist = Math.hypot(clientX - startX, clientY - startY)
    const { popoutReady } = evaluateTarget(clientX, clientY, dist, false)
    const snapshot = {
      hoverTabIndex: tabPointerDragState.hoverTabIndex,
      hoverInsertAfter: tabPointerDragState.hoverInsertAfter,
      hoverTabsContainer: tabPointerDragState.hoverTabsContainer,
      hoverTerminalTabId: tabPointerDragState.hoverTerminalTabId,
      hoverTerminalDropPos: tabPointerDragState.hoverTerminalDropPos,
      hoverPanelId: tabPointerDragState.hoverPanelId,
      hoverPanelWorkspaceTabId: tabPointerDragState.hoverPanelWorkspaceTabId,
      hoverPanelDropPos: tabPointerDragState.hoverPanelDropPos,
      hoverEmptyWorkspaceId: tabPointerDragState.hoverEmptyWorkspaceId,
      popoutReady,
    }

    const sx = screenX || lastScreenX
    const sy = screenY || lastScreenY

    suppressTrailingClick()
    cleanup()

    const tabs = opts.tabStore.tabs
    if (snapshot.hoverTabIndex !== null) {
      const fromIdx = tabs.findIndex(t => t.id === opts.tabId)
      if (fromIdx !== -1) {
        let toIdx = snapshot.hoverTabIndex + (snapshot.hoverInsertAfter ? 1 : 0)
        if (toIdx > fromIdx) toIdx--
        if (fromIdx !== toIdx) {
          opts.tabStore.moveTab(fromIdx, toIdx)
        }
      }
      restoreSwitchedTab()
      return
    }

    if (snapshot.hoverTabsContainer) {
      const fromIdx = tabs.findIndex(t => t.id === opts.tabId)
      const toIdx = tabs.length - 1
      if (fromIdx !== -1 && fromIdx !== toIdx) {
        opts.tabStore.moveTab(fromIdx, toIdx)
      }
      restoreSwitchedTab()
      return
    }

    if (snapshot.hoverTerminalTabId && snapshot.hoverTerminalDropPos && opts.tabType === 'terminal') {
      if (snapshot.hoverTerminalTabId !== opts.tabId) {
        const direction =
          snapshot.hoverTerminalDropPos === 'left' || snapshot.hoverTerminalDropPos === 'right'
            ? 'horizontal'
            : 'vertical'
        const insertBefore = snapshot.hoverTerminalDropPos === 'left' || snapshot.hoverTerminalDropPos === 'top'
        const targetId = snapshot.hoverTerminalTabId
        nextTick(() => {
          opts.tabStore.mergeToWorkspace(opts.tabId, targetId, direction, insertBefore)
        })
      }
      return
    }

    if (
      snapshot.hoverPanelId &&
      snapshot.hoverPanelWorkspaceTabId &&
      snapshot.hoverPanelDropPos &&
      opts.tabType === 'terminal'
    ) {
      const draggedTab = tabs.find(t => t.id === opts.tabId)
      if (draggedTab && draggedTab.type === 'terminal') {
        const direction =
          snapshot.hoverPanelDropPos === 'left' || snapshot.hoverPanelDropPos === 'right'
            ? 'horizontal'
            : 'vertical'
        const insertBefore = snapshot.hoverPanelDropPos === 'left' || snapshot.hoverPanelDropPos === 'top'
        opts.tabStore.addPanelToWorkspaceTab(
          opts.tabId,
          snapshot.hoverPanelWorkspaceTabId,
          snapshot.hoverPanelId,
          direction,
          insertBefore,
        )
        opts.panelStore.movePanelToTab(draggedTab.panelId, snapshot.hoverPanelWorkspaceTabId)
      }
      return
    }

    if (snapshot.hoverEmptyWorkspaceId && opts.tabType === 'terminal') {
      const draggedTab = tabs.find(t => t.id === opts.tabId)
      if (draggedTab && draggedTab.type === 'terminal') {
        opts.tabStore.addPanelToWorkspaceTab(opts.tabId, snapshot.hoverEmptyWorkspaceId, '', 'horizontal', false)
        opts.tabStore.setActiveTab(snapshot.hoverEmptyWorkspaceId)
      }
      return
    }

    if (snapshot.popoutReady && opts.canPopout && tabs.some(t => t.id === opts.tabId)) {
      triggerPopout(sx, sy)
      return
    }

    restoreSwitchedTab()
  }

  function onPointerMove(ev: PointerEvent) {
    if (pointerId !== undefined && ev.pointerId !== undefined && ev.pointerId !== pointerId) return
    if ((ev.buttons ?? 0) > 0) {
      sawButtonsDown = true
    } else if (sawButtonsDown && ev.buttons === 0) {
      if (started) {
        finishRelease(ev.clientX || 0, ev.clientY || 0, ev.screenX || 0, ev.screenY || 0)
      } else {
        cleanup()
      }
      return
    }
    const clientX = ev.clientX || 0
    const clientY = ev.clientY || 0
    if (ev.screenX || ev.screenY) {
      lastScreenX = ev.screenX
      lastScreenY = ev.screenY
    }
    const dist = Math.hypot(clientX - startX, clientY - startY)

    if (!started) {
      if (dist < 6) return
      started = true
      document.body.style.userSelect = 'none'
      tabPointerDragState.active = true
      tabPointerDragState.tabId = opts.tabId
      tabPointerDragState.tabType = opts.tabType
      tabPointerDragState.canPopout = opts.canPopout
      opts.tabStore.setDraggingTabId(opts.tabId)
      ghost = createGhostElement(opts.tabName, opts.popoutLabel)
      document.body.appendChild(ghost.root)
    }

    if (
      opts.canPopout &&
      !escaped &&
      (clientX < -4 || clientY < -4 || clientX > window.innerWidth + 4 || clientY > window.innerHeight + 4)
    ) {
      popoutNow(ev.screenX || lastScreenX, ev.screenY || lastScreenY)
      return
    }

    const { popoutReady } = evaluateTarget(clientX, clientY, dist, true)
    tabPointerDragState.popoutReady = popoutReady
    updateGhost(clientX, clientY, popoutReady)
  }

  function onPointerUp(ev: PointerEvent) {
    if (pointerId !== undefined && ev.pointerId !== undefined && ev.pointerId !== pointerId) return
    if (!started) {
      cleanup()
      return
    }
    finishRelease(ev.clientX || 0, ev.clientY || 0, ev.screenX || 0, ev.screenY || 0)
  }

  function onMouseUp(ev: MouseEvent) {
    if (ev.button !== 0 || !started) return
    finishRelease(ev.clientX || 0, ev.clientY || 0, ev.screenX || 0, ev.screenY || 0)
  }

  activeCancelFn = onCancel
  window.addEventListener('pointermove', onPointerMove, true)
  window.addEventListener('pointerup', onPointerUp, true)
  window.addEventListener('mouseup', onMouseUp, true)
  window.addEventListener('pointercancel', onPointerCancel, true)
  window.addEventListener('pointerout', onWindowPointerOut, true)
  window.addEventListener('mouseout', onWindowPointerOut, true)
  window.addEventListener('keydown', onKeyDown, true)
  window.addEventListener('blur', onWindowBlur, false)
  document.addEventListener('mouseleave', onDocumentLeave)
  document.documentElement?.addEventListener('pointerleave', onDocumentLeave)
}
