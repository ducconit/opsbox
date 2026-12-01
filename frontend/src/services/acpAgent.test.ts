import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'

const eventListeners = new Map<string, Set<(ev: { data: any }) => void>>()

const mockSendPrompt = vi.fn()
const mockCancelPrompt = vi.fn(async () => {})
const mockResolvePermission = vi.fn(async () => {})
const mockCloseSession = vi.fn(async () => {})

vi.mock('@wailsio/runtime', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@wailsio/runtime')>()
  return {
    ...actual,
    Events: {
      ...actual.Events,
      On: (name: string, cb: (ev: { data: any }) => void) => {
        let set = eventListeners.get(name)
        if (!set) {
          set = new Set()
          eventListeners.set(name, set)
        }
        set.add(cb)
        return () => {
          set?.delete(cb)
        }
      },
    },
  }
})

vi.mock('../../bindings/github.com/ys-ll/uniterm/app', () => ({
  ACPSendPrompt: (req: any) => mockSendPrompt(req),
  ACPCancelPrompt: (sid: string) => mockCancelPrompt(sid),
  ACPResolvePermission: (reqId: string, optionId: string, cancelled: boolean) =>
    mockResolvePermission(reqId, optionId, cancelled),
  ACPCloseSession: (sid: string) => mockCloseSession(sid),
  SaveAISessions: async () => {},
  LoadAISessions: async () => ({ sessions: [], currentSessionId: '' }),
}))

vi.mock('../stores/localStateStore', () => ({
  useLocalStateStore: () => ({
    state: {},
    loaded: true,
    update: async () => {},
    init: async () => {},
  }),
}))

vi.mock('../stores/settingsStore', () => ({
  useSettingsStore: () => ({
    settings: {
      ai: {
        mode: 'confirm_dangerous',
      },
    },
  }),
}))

import { useAIStore } from '../stores/aiStore'
import {
  approveACPPermission,
  cancelACPTurn,
  rejectACPPermission,
  runACPAgent,
} from './acpAgent'
import type { AIModelConfig } from '../types/settings'

function emitWails(name: string, data: any) {
  for (const cb of eventListeners.get(name) || []) {
    cb({ data })
  }
}

const sampleModel: AIModelConfig = {
  id: 'm-acp',
  name: 'Antigravity CLI',
  apiKey: '',
  baseURL: '',
  model: 'gemini-4-neon-high',
  protocol: 'acp',
  acpCommand: 'agy',
  acpArgs: ['acp', '--stdio'],
  acpAttachMcp: true,
}

describe('acpAgent service', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    eventListeners.clear()
    mockSendPrompt.mockReset()
    mockCancelPrompt.mockClear()
    mockResolvePermission.mockClear()
    mockCloseSession.mockClear()
  })

  it('streams thought, text, tool calls, and handles interactive permission approval', async () => {
    const store = useAIStore()
    store.createSession('ACP Chat')

    mockSendPrompt.mockImplementation(async (req: any) => {
      emitWails('acp:update', {
        chatSessionId: req.chatSessionId,
        turnId: req.turnId,
        kind: 'thought',
        text: 'Checking workspace...',
      })
      emitWails('acp:update', {
        chatSessionId: req.chatSessionId,
        turnId: req.turnId,
        kind: 'tool_call',
        toolCallId: 'tc-1',
        title: 'Run uname',
        toolKind: 'execute',
        rawInput: { command: 'uname -a' },
      })
      emitWails('acp:permission', {
        requestId: 'acp-perm-1',
        chatSessionId: req.chatSessionId,
        turnId: req.turnId,
        toolCallId: 'tc-1',
        title: 'Run uname',
        kind: 'execute',
        rawInput: { command: 'uname -a' },
        options: [
          { optionId: 'allow_once', name: 'Allow once', kind: 'allow_once' },
          { optionId: 'reject_once', name: 'Reject', kind: 'reject_once' },
        ],
      })

      expect(store.pendingCommand?.acpRequestId).toBe('acp-perm-1')
      expect(store.pendingCommand?.acpOptions).toHaveLength(2)

      await approveACPPermission('allow_once')
      expect(mockResolvePermission).toHaveBeenCalledWith('acp-perm-1', 'allow_once', false)
      expect(store.pendingCommand).toBeNull()

      emitWails('acp:update', {
        chatSessionId: req.chatSessionId,
        turnId: req.turnId,
        kind: 'tool_call_update',
        toolCallId: 'tc-1',
        status: 'completed',
        rawOutput: 'Linux x86_64',
      })
      emitWails('acp:update', {
        chatSessionId: req.chatSessionId,
        turnId: req.turnId,
        kind: 'text',
        text: 'System is Linux x86_64.',
      })
      return { sessionId: 'acp-sid', stopReason: 'end_turn' }
    })

    await runACPAgent(sampleModel, 'Check OS')

    const assistants = store.messages.filter(m => m.role === 'assistant')
    expect(assistants).toHaveLength(2)
    expect(assistants[0]?.thinking).toBe('Checking workspace...')
    expect(assistants[0]?.tool_calls?.[0]?.id).toBe('tc-1')
    expect(assistants[1]?.content).toBe('System is Linux x86_64.')

    const toolMsg = store.messages.find(m => m.role === 'tool' && m.tool_call_id === 'tc-1')
    expect(toolMsg?.content).toBe('Linux x86_64')
    expect(store.isRunning).toBe(false)
  })

  it('reconciles finalSegmentText in a new assistant bubble below tool calls when trailing events are missed', async () => {
    const store = useAIStore()
    store.createSession('ACP Fallback Chat')

    mockSendPrompt.mockImplementation(async (req: any) => {
      emitWails('acp:update', {
        chatSessionId: req.chatSessionId,
        turnId: req.turnId,
        kind: 'tool_call',
        toolCallId: 'tc-9',
        title: 'Run uniterm_exec',
        toolKind: 'execute',
        rawInput: { command: 'uptime' },
      })
      emitWails('acp:update', {
        chatSessionId: req.chatSessionId,
        turnId: req.turnId,
        kind: 'tool_call_update',
        toolCallId: 'tc-9',
        status: 'completed',
        rawOutput: 'up 10 days',
      })
      return {
        sessionId: 'acp-sid',
        stopReason: 'end_turn',
        text: '## Final Report\nAll services healthy.',
        finalSegmentText: '## Final Report\nAll services healthy.',
      }
    })

    await runACPAgent(sampleModel, 'Report status')

    const assistants = store.messages.filter(m => m.role === 'assistant')
    expect(assistants).toHaveLength(2)
    expect(assistants[0]?.tool_calls?.[0]?.id).toBe('tc-9')
    expect(assistants[1]?.content).toBe('## Final Report\nAll services healthy.')
    const lastRole = store.messages[store.messages.length - 1]?.role
    expect(lastRole).toBe('assistant')
  })

  it('rejects ACP permission via reject_once option and forwards cancel', async () => {
    const store = useAIStore()
    store.createSession('ACP Chat 2')

    store.setPendingCommand({
      messageId: 'm-1',
      toolId: 'tc-2',
      toolName: 'Delete file',
      command: 'rm -rf /tmp/x',
      risk: 'delete',
      dangerous: true,
      acpRequestId: 'acp-perm-2',
      acpOptions: [
        { optionId: 'allow_once', name: 'Allow', kind: 'allow_once' },
        { optionId: 'reject_once', name: 'Deny', kind: 'reject_once' },
      ],
    })

    await rejectACPPermission()
    expect(mockResolvePermission).toHaveBeenCalledWith('acp-perm-2', 'reject_once', false)
    expect(store.pendingCommand).toBeNull()

    await cancelACPTurn(store.currentSessionId)
    expect(mockCancelPrompt).toHaveBeenCalledWith(store.currentSessionId)
  })
})
