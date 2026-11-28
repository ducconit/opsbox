import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'

const mockDisableSessionOutputLog = vi.fn().mockResolvedValue(undefined)
const mockRegisterSessionForPanel = vi.fn().mockResolvedValue(undefined)
const mockUnregisterSession = vi.fn().mockResolvedValue(undefined)

vi.mock('../../bindings/github.com/ys-ll/uniterm/app', () => ({
  DisableSessionOutputLog: (...args: any[]) => mockDisableSessionOutputLog(...args),
  RegisterSessionForPanel: (...args: any[]) => mockRegisterSessionForPanel(...args),
  UnregisterSession: (...args: any[]) => mockUnregisterSession(...args),
}))

import { usePanelStore } from './panelStore'

describe('panelStore detachPanel vs removePanel', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    mockDisableSessionOutputLog.mockClear()
    mockUnregisterSession.mockClear()
  })

  it('detachPanel drops local panel state without unregistering or stopping output logs in Go', () => {
    const store = usePanelStore()
    const p1 = store.createPanel(null, 'ssh')
    store.bindSession(p1.id, 'sess-live-1')

    store.detachPanel(p1.id)

    expect(store.getPanel(p1.id)).toBeUndefined()
    expect(mockDisableSessionOutputLog).not.toHaveBeenCalled()
    expect(mockUnregisterSession).not.toHaveBeenCalled()
  })

  it('removePanel disables output log and unregisters session when permanently closing', () => {
    const store = usePanelStore()
    const p2 = store.createPanel(null, 'ssh')
    store.bindSession(p2.id, 'sess-dead-2')

    store.removePanel(p2.id)

    expect(store.getPanel(p2.id)).toBeUndefined()
    expect(mockDisableSessionOutputLog).toHaveBeenCalledWith(p2.id)
    expect(mockUnregisterSession).toHaveBeenCalledWith('sess-dead-2')
  })
})
