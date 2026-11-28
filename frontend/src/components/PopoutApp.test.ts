// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, defineComponent, nextTick } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import ElementPlus from 'element-plus'

const { mockGetPopoutSpec, mockDockPopoutWindow, mockListSessions, mockDisposeTerminal, mockSetTitle, mockMsgError } = vi.hoisted(() => ({
  mockGetPopoutSpec: vi.fn(),
  mockDockPopoutWindow: vi.fn(),
  mockListSessions: vi.fn(),
  mockDisposeTerminal: vi.fn(),
  mockSetTitle: vi.fn(),
  mockMsgError: vi.fn(),
}))

vi.mock('@wailsio/runtime', () => ({
  Window: { SetTitle: mockSetTitle },
  Events: { On: vi.fn(() => () => {}), Emit: vi.fn() },
}))

vi.mock('../services/message', () => ({
  msg: {
    error: mockMsgError,
    success: vi.fn(),
    warning: vi.fn(),
  },
}))

vi.mock('../../bindings/github.com/ys-ll/uniterm/app', () => ({
  GetPopoutSpec: (...args: any[]) => mockGetPopoutSpec(...args),
  DockPopoutWindow: (...args: any[]) => mockDockPopoutWindow(...args),
  ListSessions: (...args: any[]) => mockListSessions(...args),
  DisableSessionOutputLog: vi.fn().mockResolvedValue(undefined),
  RegisterSessionForPanel: vi.fn().mockResolvedValue(undefined),
  UnregisterSession: vi.fn().mockResolvedValue(undefined),
}))

vi.mock('../services/terminalManager', () => ({
  disposeTerminal: (...args: any[]) => mockDisposeTerminal(...args),
}))

vi.mock('../stores/settingsStore', () => ({
  useSettingsStore: () => ({
    applyTheme: vi.fn(),
    settings: { language: 'en' },
  }),
}))

vi.mock('./Panel.vue', () => ({
  default: defineComponent({
    name: 'PanelStub',
    props: ['panel', 'showHeader', 'isActive'],
    template: '<div class="panel-stub">{{ panel.sessionId }}</div>',
  }),
}))

vi.mock('./FileTabContent.vue', () => ({
  default: defineComponent({
    name: 'FileTabContentStub',
    props: ['panelId'],
    template: '<div class="file-tab-stub">{{ panelId }}</div>',
  }),
}))

import PopoutApp from './PopoutApp.vue'
import { useSessionStore } from '../stores/sessionStore'

const mountedApps: ReturnType<typeof createApp>[] = []

afterEach(() => {
  mountedApps.splice(0).forEach(a => a.unmount())
  document.body.innerHTML = ''
})

async function flushAsync() {
  for (let i = 0; i < 6; i++) {
    await Promise.resolve()
    await nextTick()
  }
}

describe('PopoutApp component', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
  })

  it('loads spec, sets OS window title, seeds raw ANSI history before mounting Panel, and docks cleanly', async () => {
    mockGetPopoutSpec.mockResolvedValue({
      windowId: 'popout-7',
      tabType: 'terminal',
      title: 'prod-web',
      sessionId: 'sess-7',
      protocol: 'ssh',
      panelId: 'panel-orig',
      snapshot: '\x1b[32muser@prod:~$\x1b[0m ls\r\n',
    })
    mockListSessions.mockResolvedValue([{ id: 'sess-7', status: 'connected' }])

    const root = document.createElement('div')
    document.body.appendChild(root)
    const app = createApp(PopoutApp, { windowId: 'popout-7' })
    mountedApps.push(app)
    app.use(createPinia())
    setActivePinia(app.config.globalProperties.$pinia)
    app.use(ElementPlus)
    app.mount(root)

    await flushAsync()

    expect(mockGetPopoutSpec).toHaveBeenCalledWith('popout-7')
    expect(mockSetTitle).toHaveBeenCalledWith('prod-web — OpsBox')
    expect(document.title).toBe('prod-web — OpsBox')
    expect(root.querySelector('.panel-stub')?.textContent).toBe('sess-7')

    const sessions = useSessionStore()
    expect(sessions.getStatus('sess-7')).toBe('connected')
    expect(sessions.getData('sess-7')).toBe('\x1b[32muser@prod:~$\x1b[0m ls\r\n')

    // If DockPopoutWindow fails, live terminal & session buffer MUST stay intact.
    mockDockPopoutWindow.mockRejectedValueOnce(new Error('ipc busy'))
    const dockBtn = root.querySelector('.popout-dock-btn') as HTMLButtonElement
    dockBtn.click()
    await flushAsync()

    expect(mockDisposeTerminal).not.toHaveBeenCalled()
    expect(mockMsgError).toHaveBeenCalledTimes(1)
    expect(sessions.getData('sess-7')).toBe('\x1b[32muser@prod:~$\x1b[0m ls\r\n')

    // When DockPopoutWindow resolves, snapshot is handed back and local session is disposed.
    mockDockPopoutWindow.mockResolvedValueOnce(undefined)
    dockBtn.click()
    await flushAsync()

    expect(mockDockPopoutWindow).toHaveBeenLastCalledWith('popout-7', '\x1b[32muser@prod:~$\x1b[0m ls\r\n')
    expect(mockDisposeTerminal).toHaveBeenCalledWith('sess-7')
    expect(sessions.getData('sess-7')).toBe('')
  })
})
