import type { LayoutNode } from '../types/workspace'

export interface NativeWindowDragHandlers {
  onEnter?: () => void
  onOver?: (x: number, y: number) => void
  onLeave?: () => void
}

interface NativeDragBridgeState {
  subscribers: Set<NativeWindowDragHandlers>
  wrappedWails: object | null
}

/** Parses `?popout=<windowId>` from location.search with `#popout=<windowId>` fallback. */
export function parsePopoutWindowId(search: string, hash: string): string | null {
  const fromSearch = new URLSearchParams(search || '').get('popout')?.trim()
  if (fromSearch) return fromSearch

  const rawHash = (hash || '').replace(/^#/, '')
  if (!rawHash) return null
  const normalizedHash = rawHash.startsWith('?') ? rawHash.slice(1) : rawHash
  const fromHash = new URLSearchParams(normalizedHash).get('popout')?.trim()
  return fromHash || null
}

function getNativeDragBridgeState(): NativeDragBridgeState | null {
  if (typeof window === 'undefined') return null
  const win = window as any
  if (!win.__opsboxNativeDragBridge) {
    win.__opsboxNativeDragBridge = {
      subscribers: new Set<NativeWindowDragHandlers>(),
      wrappedWails: null,
    } satisfies NativeDragBridgeState
  }
  return win.__opsboxNativeDragBridge as NativeDragBridgeState
}

/** Subscribes to Wails v3 native GTK4/WebKitGTK window drag enter/over/leave hooks
 *  while preserving the original @wailsio/runtime OS file-drop handlers. */
export function subscribeNativeWindowDrag(handlers: NativeWindowDragHandlers): () => void {
  const bridge = getNativeDragBridgeState()
  if (!bridge) return () => {}

  const wailsObj = (window as any)._wails
  if (wailsObj && typeof wailsObj === 'object' && bridge.wrappedWails !== wailsObj) {
    try {
      const origEnter = wailsObj.handleDragEnter
      const origOver = wailsObj.handleDragOver
      const origLeave = wailsObj.handleDragLeave

      wailsObj.handleDragEnter = function (...args: any[]) {
        if (typeof origEnter === 'function') origEnter.apply(this, args)
        for (const sub of bridge.subscribers) sub.onEnter?.()
      }
      wailsObj.handleDragOver = function (x: number, y: number, ...args: any[]) {
        if (typeof origOver === 'function') origOver.call(this, x, y, ...args)
        for (const sub of bridge.subscribers) sub.onOver?.(x, y)
      }
      wailsObj.handleDragLeave = function (...args: any[]) {
        if (typeof origLeave === 'function') origLeave.apply(this, args)
        for (const sub of bridge.subscribers) sub.onLeave?.()
      }
      bridge.wrappedWails = wailsObj
    } catch {
      // Ignore if window._wails is non-writable/frozen; DOM drag fallbacks remain active.
    }
  }

  bridge.subscribers.add(handlers)
  return () => {
    bridge.subscribers.delete(handlers)
  }
}

export interface DragPopoutCheckInput {
  dropEffect: string | undefined
  clientX: number
  clientY: number
  innerWidth: number
  innerHeight: number
  escaped: boolean
  droppedInside?: boolean
  leftWindow?: boolean
  dragOverStaleMs?: number
  nearWindowEdge?: boolean
  movedDistance?: number
  margin?: number
}

/** Determines whether a tab drag that ended without hitting an in-app drop zone
 *  left the window bounds far enough to tear off into its own OS window. */
export function shouldPopoutOnDragEnd(opts: DragPopoutCheckInput): boolean {
  if (opts.escaped || opts.droppedInside) return false
  if (opts.leftWindow) return true
  if (opts.dropEffect && opts.dropEffect !== 'none') return false
  // Linux/WebKitGTK often skips window dragleave and emits dragend at (0, 0)
  // or with stale edge coords once the pointer stopped firing dragover inside.
  if (opts.clientX === 0 && opts.clientY === 0) return true
  if (opts.dragOverStaleMs !== undefined && opts.dragOverStaleMs >= 120) return true
  if (opts.nearWindowEdge && (opts.movedDistance === undefined || opts.movedDistance >= 24)) return true
  const margin = opts.margin ?? 24
  return (
    opts.clientX < -margin ||
    opts.clientY < -margin ||
    opts.clientX > opts.innerWidth + margin ||
    opts.clientY > opts.innerHeight + margin
  )
}

export interface PointerDragPopoutCheckInput {
  canPopout: boolean
  hasDropTarget: boolean
  clientX: number
  clientY: number
  innerWidth: number
  innerHeight: number
  movedDistance: number
  leftWindow?: boolean
  startY?: number
}

/** Determines whether a pointer-based tab drag should tear off into its own OS window
 *  upon release (supports window exit, out-of-window drops, clamped edge releases, and downward tear-offs). */
export function shouldPointerDragPopout(opts: PointerDragPopoutCheckInput): boolean {
  if (!opts.canPopout) return false
  if (opts.leftWindow) return true
  if (opts.hasDropTarget) return false
  if (
    opts.clientX < -4 ||
    opts.clientY < -4 ||
    opts.clientX > opts.innerWidth + 4 ||
    opts.clientY > opts.innerHeight + 4
  ) {
    return true
  }
  if (
    opts.movedDistance >= 24 &&
    (opts.clientX <= 3 || opts.clientX >= opts.innerWidth - 3 || opts.clientY >= opts.innerHeight - 3)
  ) {
    return true
  }
  if (opts.clientY <= 2) {
    const verticalTravel = opts.startY !== undefined ? opts.startY - opts.clientY : opts.movedDistance
    if (verticalTravel >= 10) return true
  }
  if (opts.clientY >= 80 && opts.movedDistance >= 40) {
    return true
  }
  return false
}

/** Converts the screen coordinates at drag-end into an initial OS window top-left
 *  position so the torn-out window spawns near the pointer. */
export function computePopoutPosition(screenX: number, screenY: number): { hasPosition: boolean; x: number; y: number } {
  if (!Number.isFinite(screenX) || !Number.isFinite(screenY) || (screenX === 0 && screenY === 0)) {
    return { hasPosition: false, x: 0, y: 0 }
  }
  return {
    hasPosition: true,
    x: Math.round(screenX - 180),
    y: Math.round(screenY - 24),
  }
}

/** Recursively replaces leaf panel IDs in a workspace LayoutNode without mutating the source tree. */
export function remapLayoutPanelIds(node: LayoutNode, idMap: ReadonlyMap<string, string>): LayoutNode {
  if (node.type === 'leaf') {
    return {
      type: 'leaf',
      panelId: idMap.get(node.panelId) ?? node.panelId,
    }
  }
  return {
    type: 'split',
    direction: node.direction,
    sizes: [...node.sizes],
    children: node.children.map(c => remapLayoutPanelIds(c, idMap)),
  }
}
