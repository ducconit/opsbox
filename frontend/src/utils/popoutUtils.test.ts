// @vitest-environment jsdom
import { describe, expect, it, vi } from 'vitest'
import {
  computePopoutPosition,
  parsePopoutWindowId,
  remapLayoutPanelIds,
  shouldPointerDragPopout,
  shouldPopoutOnDragEnd,
  subscribeNativeWindowDrag,
} from './popoutUtils'
import type { LayoutNode } from '../types/workspace'

describe('popoutUtils', () => {
  it('parses popout windowId from query string or hash fallback', () => {
    expect(parsePopoutWindowId('?popout=popout-1', '')).toBe('popout-1')
    expect(parsePopoutWindowId('', '#popout=popout-2')).toBe('popout-2')
    expect(parsePopoutWindowId('?popout=popout-1', '#popout=popout-2')).toBe('popout-1')
    expect(parsePopoutWindowId('', '')).toBeNull()
    expect(parsePopoutWindowId('?popout=%20%20', '#')).toBeNull()
  })

  it('wraps Wails native GTK drag hooks idempotently and forwards to originals', () => {
    const origEnter = vi.fn()
    const origOver = vi.fn()
    const origLeave = vi.fn()
    ;(window as any)._wails = {
      handleDragEnter: origEnter,
      handleDragOver: origOver,
      handleDragLeave: origLeave,
    }
    delete (window as any).__opsboxNativeDragBridge

    const subA = { onEnter: vi.fn(), onOver: vi.fn(), onLeave: vi.fn() }
    const subB = { onEnter: vi.fn(), onOver: vi.fn(), onLeave: vi.fn() }
    const unsubA = subscribeNativeWindowDrag(subA)
    const unsubB = subscribeNativeWindowDrag(subB)

    ;(window as any)._wails.handleDragEnter()
    ;(window as any)._wails.handleDragOver(120, 48)
    ;(window as any)._wails.handleDragLeave()

    expect(origEnter).toHaveBeenCalledTimes(1)
    expect(origOver).toHaveBeenCalledWith(120, 48)
    expect(origLeave).toHaveBeenCalledTimes(1)
    expect(subA.onEnter).toHaveBeenCalledTimes(1)
    expect(subA.onOver).toHaveBeenCalledWith(120, 48)
    expect(subA.onLeave).toHaveBeenCalledTimes(1)
    expect(subB.onLeave).toHaveBeenCalledTimes(1)

    unsubA()
    ;(window as any)._wails.handleDragLeave()
    expect(subA.onLeave).toHaveBeenCalledTimes(1)
    expect(subB.onLeave).toHaveBeenCalledTimes(2)
    unsubB()
  })

  it('detects drag tear-off when dropped outside viewport, at (0,0), or on Wayland edge flick', () => {
    const base = {
      dropEffect: 'none',
      innerWidth: 1200,
      innerHeight: 800,
      escaped: false,
    }

    expect(shouldPopoutOnDragEnd({ ...base, clientX: 500, clientY: 300 })).toBe(false)
    expect(shouldPopoutOnDragEnd({ ...base, clientX: 1210, clientY: 400 })).toBe(false) // within 24px margin
    expect(shouldPopoutOnDragEnd({ ...base, clientX: 1250, clientY: 400 })).toBe(true) // beyond right edge
    expect(shouldPopoutOnDragEnd({ ...base, clientX: -40, clientY: 400 })).toBe(true) // beyond left edge
    expect(shouldPopoutOnDragEnd({ ...base, clientX: 400, clientY: -30 })).toBe(true) // above titlebar
    expect(shouldPopoutOnDragEnd({ ...base, clientX: 400, clientY: 850 })).toBe(true) // below window
    expect(shouldPopoutOnDragEnd({ ...base, dropEffect: 'move', clientX: 1400, clientY: 400 })).toBe(false)
    expect(shouldPopoutOnDragEnd({ ...base, escaped: true, clientX: 1400, clientY: 400 })).toBe(false)

    // WebKitGTK without dragleave: dragend reports (0, 0) or stale dragover with clamped edge coords.
    expect(shouldPopoutOnDragEnd({ ...base, clientX: 0, clientY: 0 })).toBe(true)
    expect(shouldPopoutOnDragEnd({ ...base, leftWindow: true, clientX: 0, clientY: 0 })).toBe(true)
    expect(shouldPopoutOnDragEnd({ ...base, leftWindow: true, dropEffect: 'move', clientX: 400, clientY: 20 })).toBe(true)
    expect(shouldPopoutOnDragEnd({ ...base, clientX: 1198, clientY: 500, dragOverStaleMs: 140 })).toBe(true)
    expect(shouldPopoutOnDragEnd({ ...base, clientX: 300, clientY: 300, dragOverStaleMs: 50 })).toBe(false)
    expect(shouldPopoutOnDragEnd({ ...base, leftWindow: true, droppedInside: true, clientX: 0, clientY: 0 })).toBe(false)
    expect(shouldPopoutOnDragEnd({ ...base, droppedInside: true, clientX: 0, clientY: 0 })).toBe(false)
    expect(shouldPopoutOnDragEnd({ ...base, leftWindow: true, escaped: true, clientX: 0, clientY: 0 })).toBe(false)

    // Wayland edge-flick: clamped near edge with >= 24px move triggers popout, micro-drag does not.
    expect(shouldPopoutOnDragEnd({ ...base, clientX: 400, clientY: 6, nearWindowEdge: true, movedDistance: 36 })).toBe(true)
    expect(shouldPopoutOnDragEnd({ ...base, clientX: 400, clientY: 6, nearWindowEdge: true, movedDistance: 12 })).toBe(false)
    expect(shouldPopoutOnDragEnd({ ...base, clientX: 400, clientY: 6, nearWindowEdge: true, movedDistance: 36, droppedInside: true })).toBe(false)
  })

  it('evaluates pointer-drag popout across outside viewport, edge clamp, and downward tear-off', () => {
    const base = {
      canPopout: true,
      hasDropTarget: false,
      innerWidth: 1200,
      innerHeight: 800,
    }

    // Outside viewport
    expect(shouldPointerDragPopout({ ...base, clientX: 400, clientY: -20, movedDistance: 40 })).toBe(true)
    expect(shouldPointerDragPopout({ ...base, clientX: 1230, clientY: 200, movedDistance: 60 })).toBe(true)

    // Clamped edge on maximized window
    expect(shouldPointerDragPopout({ ...base, clientX: 1, clientY: 300, movedDistance: 30 })).toBe(true)
    expect(shouldPointerDragPopout({ ...base, clientX: 1, clientY: 300, movedDistance: 10 })).toBe(false)

    // Vertical downward tear-off when no drop target accepts the tab
    expect(shouldPointerDragPopout({ ...base, clientX: 300, clientY: 120, movedDistance: 80 })).toBe(true)
    expect(shouldPointerDragPopout({ ...base, clientX: 300, clientY: 40, movedDistance: 25 })).toBe(false)

    // Blocked when hovering an in-app drop target or non-popout tab
    expect(shouldPointerDragPopout({ ...base, hasDropTarget: true, clientX: 300, clientY: 160, movedDistance: 120 })).toBe(false)
    expect(shouldPointerDragPopout({ ...base, canPopout: false, clientX: 400, clientY: -30, movedDistance: 50 })).toBe(false)

    // Explicit window exit beats stale in-app edge drop target, and upward top-edge exit triggers above 10px travel
    expect(shouldPointerDragPopout({ ...base, hasDropTarget: true, leftWindow: true, clientX: 200, clientY: 12, movedDistance: 16 })).toBe(true)
    expect(shouldPointerDragPopout({ ...base, clientX: 200, clientY: 1, startY: 16, movedDistance: 15 })).toBe(true)
    expect(shouldPointerDragPopout({ ...base, clientX: 220, clientY: 12, startY: 16, movedDistance: 40 })).toBe(false)
  })

  it('computes initial OS window position including negative multi-monitor coordinates', () => {
    expect(computePopoutPosition(900, 300)).toEqual({ hasPosition: true, x: 720, y: 276 })
    expect(computePopoutPosition(-400, -100)).toEqual({ hasPosition: true, x: -580, y: -124 })
    expect(computePopoutPosition(0, 0)).toEqual({ hasPosition: false, x: 0, y: 0 })
  })

  it('remaps split workspace leaf panel IDs without mutating the source layout', () => {
    const src: LayoutNode = {
      type: 'split',
      direction: 'horizontal',
      sizes: [50, 50],
      children: [
        { type: 'leaf', panelId: 'old-1' },
        {
          type: 'split',
          direction: 'vertical',
          sizes: [40, 60],
          children: [
            { type: 'leaf', panelId: 'old-2' },
            { type: 'leaf', panelId: 'old-3' },
          ],
        },
      ],
    }
    const remapped = remapLayoutPanelIds(src, new Map([
      ['old-1', 'new-1'],
      ['old-2', 'new-2'],
      ['old-3', 'new-3'],
    ]))

    expect(remapped).toEqual({
      type: 'split',
      direction: 'horizontal',
      sizes: [50, 50],
      children: [
        { type: 'leaf', panelId: 'new-1' },
        {
          type: 'split',
          direction: 'vertical',
          sizes: [40, 60],
          children: [
            { type: 'leaf', panelId: 'new-2' },
            { type: 'leaf', panelId: 'new-3' },
          ],
        },
      ],
    })
    expect((src as any).children[0].panelId).toBe('old-1')
  })
})
