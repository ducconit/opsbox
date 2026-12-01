import { Events } from '@wailsio/runtime'
import {
  ACPCancelPrompt,
  ACPResolvePermission,
  ACPSendPrompt,
} from '../../bindings/github.com/ys-ll/uniterm/app'
import { ClientConfig, PromptAttachment, PromptRequest } from '../../bindings/github.com/ys-ll/uniterm/backend/acp/models'
import { useAIStore } from '../stores/aiStore'
import { useSettingsStore } from '../stores/settingsStore'
import type { AIAttachment, AIMessage } from '../types/ai'
import type { AIModelConfig } from '../types/settings'

export interface ACPUpdatePayload {
  chatSessionId: string
  turnId: string
  kind: 'text' | 'thought' | 'tool_call' | 'tool_call_update' | 'session_info' | 'usage'
  text?: string
  toolCallId?: string
  title?: string
  toolKind?: string
  status?: string
  rawInput?: Record<string, unknown>
  rawOutput?: string
}

export interface ACPPermissionPayload {
  requestId: string
  chatSessionId: string
  turnId: string
  toolCallId?: string
  title?: string
  kind?: string
  rawInput?: Record<string, unknown>
  options: Array<{ optionId: string; name: string; kind?: string }>
}

export interface ACPQueuedItem {
  content: string
  skillName?: string
  skillBody?: string
  commandBody?: string
  attachments?: AIAttachment[]
}

function formatACPInput(rawInput?: Record<string, unknown>): string {
  if (!rawInput || Object.keys(rawInput).length === 0) return ''
  if (typeof rawInput.command === 'string' && rawInput.command.trim()) {
    return rawInput.command
  }
  try {
    return JSON.stringify(rawInput, null, 2)
  } catch {
    return ''
  }
}

function isDangerousACPKind(kind?: string): boolean {
  const k = (kind || '').toLowerCase()
  return k === 'execute' || k === 'delete' || k === 'edit' || k === 'move'
}

export function buildACPClientConfig(model: AIModelConfig): ClientConfig {
  return new ClientConfig({
    command: (model.acpCommand || '').trim(),
    args: model.acpArgs ? [...model.acpArgs] : [],
    cwd: (model.acpCwd || '').trim(),
    model: (model.model || '').trim(),
    attachMcp: !!model.acpAttachMcp,
  })
}

export async function approveACPPermission(optionId?: string): Promise<void> {
  const store = useAIStore()
  const cmd = store.pendingCommand
  if (!cmd?.acpRequestId) return

  let chosen = optionId
  if (!chosen && cmd.acpOptions?.length) {
    const allow = cmd.acpOptions.find(o => (o.kind || '').startsWith('allow'))
    chosen = allow?.optionId || cmd.acpOptions[0].optionId
  }
  const reqId = cmd.acpRequestId
  store.clearPendingCommand()
  store.status = 'executing'
  if (chosen) {
    await ACPResolvePermission(reqId, chosen, false)
  } else {
    await ACPResolvePermission(reqId, '', true)
  }
}

export async function rejectACPPermission(): Promise<void> {
  const store = useAIStore()
  const cmd = store.pendingCommand
  if (!cmd?.acpRequestId) return

  const rejectOpt = cmd.acpOptions?.find(o => (o.kind || '').startsWith('reject'))
  const reqId = cmd.acpRequestId
  store.clearPendingCommand()
  if (rejectOpt?.optionId) {
    await ACPResolvePermission(reqId, rejectOpt.optionId, false)
  } else {
    await ACPResolvePermission(reqId, '', true)
  }
}

export async function cancelACPTurn(chatSessionId: string | null): Promise<void> {
  if (!chatSessionId) return
  await ACPCancelPrompt(chatSessionId)
}

export async function runACPAgent(
  modelConfig: AIModelConfig,
  userInput: string,
  opts?: {
    skillName?: string
    skillBody?: string
    commandBody?: string
    attachments?: AIAttachment[]
    dynamicContext?: string
    onDrainQueue?: (item: ACPQueuedItem) => Promise<void>
  },
): Promise<void> {
  const store = useAIStore()
  const settingsStore = useSettingsStore()

  if (!store.currentSessionId) {
    store.createSession()
  }
  const chatSessionId = store.currentSessionId!

  store.resetStop()
  store.isRunning = true
  store.status = 'thinking'
  store.contextStats = null
  store.thinkingText = ''
  store.thinkingStartedAt = 0

  const skillName = opts?.skillName
  const skillBody = opts?.skillBody
  const commandBody = opts?.commandBody
  const attachments = opts?.attachments

  let promptText = userInput
  let contextHeader = opts?.dynamicContext || ''
  if (skillName && skillBody) {
    const skillCtx = `[Skill: ${skillName}]\n${skillBody}`
    contextHeader = contextHeader ? `${skillCtx}\n\n${contextHeader}` : skillCtx
    store.addSkillCard(skillName, 'explicit')
    if (!promptText) promptText = `Please run skill "${skillName}".`
  }
  if (commandBody) {
    const cmdCtx = `[Command]\n${commandBody}`
    contextHeader = contextHeader ? `${cmdCtx}\n\n${contextHeader}` : cmdCtx
    if (!promptText) promptText = 'Please execute command.'
  }

  if (promptText || contextHeader || attachments?.length) {
    store.addMessage({
      id: `msg-${Date.now()}`,
      role: 'user',
      content: promptText,
      _contextHeader: contextHeader || undefined,
      attachments: attachments?.length ? attachments : undefined,
    })
  }

  const fullPrompt = contextHeader ? `${contextHeader}\n\n${promptText}` : promptText
  let msgSeq = 0
  const nextMsgId = () => `msg-${Date.now()}-${++msgSeq}`

  let currentMsg = store.addMessage({
    id: nextMsgId(),
    role: 'assistant',
    content: '',
  })
  let currentMsgHasTools = false
  let pendingPermMsgId: string | null = null
  let totalStreamedText = ''
  let currentSegmentText = ''
  let anyToolCalls = false

  const turnId = `acp-turn-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
  let turnThinkingStart = 0

  const finalizeThinkingDuration = () => {
    if (turnThinkingStart && currentMsg.thinking && !currentMsg.thinkingDurationMs) {
      currentMsg.thinkingDurationMs = Date.now() - turnThinkingStart
    }
    turnThinkingStart = 0
  }

  const ensurePostToolAssistantMsg = () => {
    if (!currentMsgHasTools) return
    finalizeThinkingDuration()
    currentMsg = store.addMessage({
      id: nextMsgId(),
      role: 'assistant',
      content: '',
    })
    currentMsgHasTools = false
    currentSegmentText = ''
  }

  const upsertToolCall = (ev: ACPUpdatePayload) => {
    if (!ev.toolCallId) return
    anyToolCalls = true
    currentMsgHasTools = true
    if (!currentMsg.tool_calls) {
      currentMsg.tool_calls = []
    }
    const existing = currentMsg.tool_calls.find(tc => tc.id === ev.toolCallId)
    const argsStr = ev.rawInput ? JSON.stringify(ev.rawInput) : '{}'
    if (existing) {
      if (ev.title) existing.function.name = ev.title
      if (ev.rawInput) existing.function.arguments = argsStr
    } else {
      currentMsg.tool_calls.push({
        id: ev.toolCallId,
        type: 'function',
        function: {
          name: ev.title || ev.toolKind || 'acp_tool',
          arguments: argsStr,
        },
      })
    }
  }

  const upsertToolResult = (ev: ACPUpdatePayload) => {
    if (!ev.toolCallId) return
    const output = ev.rawOutput || (ev.status ? `[${ev.status}]` : '')
    if (!output) return
    const existing = store.messages.find(m => m.role === 'tool' && m.tool_call_id === ev.toolCallId)
    if (existing) {
      existing.content = output
    } else {
      store.addMessage({
        id: nextMsgId(),
        role: 'tool',
        content: output,
        tool_call_id: ev.toolCallId,
      })
    }
  }

  const unsubUpdate = Events.On('acp:update', (wrapped) => {
    const ev = (wrapped?.data ?? wrapped) as ACPUpdatePayload
    if (!ev || ev.chatSessionId !== chatSessionId || ev.turnId !== turnId) return

    switch (ev.kind) {
      case 'thought':
        if (ev.text) {
          ensurePostToolAssistantMsg()
          if (!turnThinkingStart) {
            turnThinkingStart = Date.now()
            store.thinkingStartedAt = turnThinkingStart
          }
          store.thinkingText += ev.text
          currentMsg.thinking = (currentMsg.thinking || '') + ev.text
          store.status = 'thinking'
        }
        break
      case 'text':
        if (ev.text) {
          ensurePostToolAssistantMsg()
          finalizeThinkingDuration()
          currentMsg.content += ev.text
          totalStreamedText += ev.text
          currentSegmentText += ev.text
          store.status = 'outputting'
        }
        break
      case 'tool_call':
        finalizeThinkingDuration()
        upsertToolCall(ev)
        currentSegmentText = ''
        store.status = 'executing'
        break
      case 'tool_call_update':
        finalizeThinkingDuration()
        upsertToolCall(ev)
        currentSegmentText = ''
        if (ev.rawOutput || ev.status === 'completed' || ev.status === 'failed') {
          upsertToolResult(ev)
        }
        break
    }
  })

  const unsubPerm = Events.On('acp:permission', (wrapped) => {
    const ev = (wrapped?.data ?? wrapped) as ACPPermissionPayload
    if (!ev || ev.chatSessionId !== chatSessionId || ev.turnId !== turnId) return
    finalizeThinkingDuration()
    store.status = 'confirming'
    pendingPermMsgId = currentMsg.id
    store.setPendingCommand({
      messageId: currentMsg.id,
      toolId: ev.toolCallId || ev.requestId,
      toolName: ev.title || ev.kind || 'ACP Permission',
      command: formatACPInput(ev.rawInput) || ev.title || ev.requestId,
      risk: ev.kind || 'permission',
      dangerous: isDangerousACPKind(ev.kind),
      acpRequestId: ev.requestId,
      acpOptions: ev.options || [],
    })
  })

  try {
    const req = new PromptRequest({
      chatSessionId,
      turnId,
      config: buildACPClientConfig(modelConfig),
      text: fullPrompt,
      attachments: (attachments || []).map(att => new PromptAttachment({
        kind: att.kind,
        name: att.name,
        mimeType: att.mime,
        data: att.data,
      })),
      autoApprove: settingsStore.settings.ai.mode === 'bypass',
    })
    const res = await ACPSendPrompt(req)
    // Allow any trailing Wails acp:update events to flush before unsubscribing.
    await new Promise(resolve => setTimeout(resolve, 25))
    finalizeThinkingDuration()

    const fallbackFinal = (res?.finalSegmentText || '').trim()
    const fallbackAll = (res?.text || '').trim()
    if (fallbackFinal && currentSegmentText.length < (res?.finalSegmentText || '').length) {
      ensurePostToolAssistantMsg()
      currentMsg.content = res!.finalSegmentText
    } else if (!totalStreamedText && fallbackAll) {
      ensurePostToolAssistantMsg()
      currentMsg.content = res!.text
    } else if (!totalStreamedText && !anyToolCalls && !store.stopRequested) {
      currentMsg.content = '[No response received from ACP agent.]'
    }
  } catch (e: any) {
    finalizeThinkingDuration()
    const raw = e?.message || String(e)
    const isCancelled = store.stopRequested || /cancel/i.test(raw)
    if (isCancelled) {
      currentMsg.content = currentMsg.content
        ? `${currentMsg.content}\n\n[INTERRUPTED]`
        : '[INTERRUPTED]'
    } else {
      currentMsg.content = currentMsg.content
        ? `${currentMsg.content}\n\n[Error: ${raw}]`
        : `[Error: ${raw}]`
    }
  } finally {
    unsubUpdate?.()
    unsubPerm?.()
    if (pendingPermMsgId && store.pendingCommand?.messageId === pendingPermMsgId) {
      store.clearPendingCommand()
    }
    store.isRunning = false
    store.thinkingText = ''
    store.thinkingStartedAt = 0
    store.doSave()
  }

  if (!store.stopRequested && store.queuedMessages.length > 0 && opts?.onDrainQueue) {
    const next = store.queuedMessages.shift()
    if (next) {
      await opts.onDrainQueue({
        content: next.content,
        skillName: next.skillName,
        skillBody: next.skillBody,
        commandBody: next.commandBody,
        attachments: next.attachments,
      })
    }
  }
}
