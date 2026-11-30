/**
 * vrm-bot-bridge — VRMLanServer desktop Bot 实时房间聊天 → DSH 会话。
 *
 * 链路：Bot 的 WebSocket(/api/v1/bot/ws, topics=chat, excludeSelf=true) → 去抖合并
 *       → agent.followup() 注入对应 Session 并唤醒 Agent → Agent 用 MCP 工具(或本插件
 *       的 REST 回写)在世界里回复。
 *
 * v1 只接纯文本 chat；不订阅也不处理 voice_utterance / voice_pcm 等音频事件。
 *
 * 依赖 Node 内置 fetch / WebSocket（Node ≥ 22）和 DSH Host 的服务及配置 schema。
 */

import { randomUUID } from 'node:crypto'
import { appendFileSync, readFileSync, statSync, writeFileSync } from 'node:fs'
import { Schema } from './config-schema.js'

export const name = 'vrm-bot-bridge'
export const inject = ['agents', 'systemPrompt']

const DEFAULTS = {
  /** Bot 网关根地址；listenAddr 可在 bot_config.json 中改。 */
  baseUrl: 'http://127.0.0.1:25600',
  /** 鉴权 token；留空则尝试 DSH 凭据 (tokenRef)、botConfigPath 或环境变量 VRM_BOT_AUTH_TOKEN。 */
  authToken: '',
  /** 与 vrm-bot-mcp 共用的 DSH 凭据引用名；authToken 留空时从 DSH 凭据存储读取。 */
  tokenRef: 'VRM_BOT_MCP_TOKEN',
  /** 直接指向 bot_config.json，自动读取 authToken 与 listenAddr。 */
  botConfigPath: '',
  /** 'fixed' 绑固定 Session；'per_room' 按 roomId 走 roomSessions 映射。 */
  sessionRouting: 'fixed',
  /** fixed 模式下目标 Session；留空 = 最新的根 Agent。 */
  sessionId: '',
  /** per_room 模式的映射，如 { "0": "session-xxx", "1": "session-yyy" }。 */
  roomSessions: {},
  /** 同一房间短时间连发的合并窗口。 */
  debounceMs: 350,
  /** 语音流式转写静默合并窗口（等待玩家说完再送入上下文）。 */
  voiceDebounceMs: 1800,
  /** 单次缓冲保留的最大消息行数，超出时丢弃最早记录。 */
  maxPendingLines: 20,
  /** 语音缓冲最大存活时间（ms），避免过期语音堆积触发过时回复。 */
  maxVoiceAgeMs: 60000,
  /** true 时把 Agent 的最终文本回复 POST 回 /api/v1/bot/chat。 */
  autoReplyViaRest: false,
  /** 可选：lastSeq 持久化文件，热重载/重启后从断点续传。 */
  stateFile: '',
  /** 是否同步订阅 Bot 端本地语音识别 (voice_asr / voice_transcript)。 */
  enableVoiceAsr: true,
  /** 是否接收其他玩家拍摄分享的现场照片并在下次触发对话时作为上下文注入。 */
  enablePhotos: true,
  /** 单轮最多自动附带的未读玩家现场照片数量。 */
  maxPhotosPerTurn: 4,
  /** true 时额外以内联 image content block 随文本一并注入（仅多模态模型启用）。 */
  inlinePhotoBlocks: false,
  /** 是否在 Bot 收到消息并等待/生成回复时显示头顶思考状态气泡。 */
  enableThinkingBubble: true,
  /** 心跳间隔；服务端 pong 应答。 */
  heartbeatMs: 25000,
  /** 注入文本里每条消息的最大字符数。 */
  maxTextChars: 1200,
  /** 注入给模型的行首标记，系统提示词里会引用它。 */
  marker: '[VRM Room',
  /** 是否注册一段系统提示词，说明如何回复房间聊天。 */
  promptSection: true,
  /** 建连后打一条日志，附带房间与在线玩家概览。 */
  logRoomState: true,
  /** 可选的镜像日志文件（Host 的 stdout 在桌面端不易查看，排障时很有用）。 */
  logFile: '',
  label: 'vrm-bot-bridge',
}

const RECONNECT_DELAYS = [1000, 2000, 5000, 15000]

export const Config = Schema.object({
  baseUrl: Schema.string().default(DEFAULTS.baseUrl).volatile(),
  authToken: Schema.string().default(DEFAULTS.authToken).role('secret').volatile(),
  tokenRef: Schema.union([
    Schema.const('VRM_BOT_MCP_TOKEN'),
    Schema.const('VRM_BOT_MCP_ALT_TOKEN'),
  ]).default(DEFAULTS.tokenRef).volatile(),
  botConfigPath: Schema.string().default(DEFAULTS.botConfigPath),
  sessionRouting: Schema.union([Schema.const('fixed'), Schema.const('per_room')]).default(DEFAULTS.sessionRouting),
  sessionId: Schema.string().default(DEFAULTS.sessionId)
    .description('绑定到哪个 DSH 会话（留空 = 最新的根 Agent）').volatile(),
  roomSessions: Schema.dict(Schema.string()).default(DEFAULTS.roomSessions),
  debounceMs: Schema.number().default(DEFAULTS.debounceMs),
  voiceDebounceMs: Schema.number().default(DEFAULTS.voiceDebounceMs),
  maxPendingLines: Schema.number().default(DEFAULTS.maxPendingLines),
  maxVoiceAgeMs: Schema.number().default(DEFAULTS.maxVoiceAgeMs),
  autoReplyViaRest: Schema.boolean().default(DEFAULTS.autoReplyViaRest),
  stateFile: Schema.string().default(DEFAULTS.stateFile),
  enableVoiceAsr: Schema.boolean().default(DEFAULTS.enableVoiceAsr).volatile(),
  enablePhotos: Schema.boolean().default(DEFAULTS.enablePhotos),
  maxPhotosPerTurn: Schema.number().default(DEFAULTS.maxPhotosPerTurn),
  inlinePhotoBlocks: Schema.boolean().default(DEFAULTS.inlinePhotoBlocks),
  enableThinkingBubble: Schema.boolean().default(DEFAULTS.enableThinkingBubble),
  heartbeatMs: Schema.number().default(DEFAULTS.heartbeatMs),
  maxTextChars: Schema.number().default(DEFAULTS.maxTextChars),
  marker: Schema.string().default(DEFAULTS.marker),
  promptSection: Schema.boolean().default(DEFAULTS.promptSection),
  logRoomState: Schema.boolean().default(DEFAULTS.logRoomState),
  logFile: Schema.string().default(DEFAULTS.logFile),
  label: Schema.string().default(DEFAULTS.label),
})

export function apply(ctx, config) {
  const cfg = { ...DEFAULTS, ...(config ?? {}) }
  const logFile = String(cfg.logFile || '')

  const format = value => {
    if (typeof value === 'string') return value
    try { return JSON.stringify(value) } catch { return String(value) }
  }
  const mirror = (level, args) => {
    if (!logFile) return
    try {
      const line = `${new Date().toISOString()} ${level} ${args.map(format).join(' ')}\n`
      appendFileSync(logFile, line)
    } catch { /* 日志失败不能影响主链路 */ }
  }
  const log = (...args) => { console.log(`[${cfg.label}]`, ...args); mirror('INFO', args) }
  const warn = (...args) => { console.warn(`[${cfg.label}]`, ...args); mirror('WARN', args) }

  if (logFile) {
    // 超过 2 MiB 就重开，避免长期运行无限增长。
    try {
      if (statSync(logFile).size > 2 * 1024 * 1024) writeFileSync(logFile, '')
    } catch { /* 文件还不存在 */ }
  }

  const agents = ctx.agents
  if (!agents) {
    warn('没有 ctx.agents 服务，桥保持不激活')
    return
  }

  // ---- 鉴权与地址 -----------------------------------------------------------
  const readVolatile = (value, fallback) => {
    const raw = typeof value === 'object' && value !== null && typeof value.get === 'function'
      ? value.get()
      : value
    return raw === undefined ? fallback : raw
  }
  const readConfiguredBaseUrl = () =>
    String(readVolatile(cfg.baseUrl, DEFAULTS.baseUrl) || DEFAULTS.baseUrl).replace(/\/+$/, '')
  const readConfiguredAuthToken = () =>
    String(readVolatile(cfg.authToken, DEFAULTS.authToken) || '').trim()
  const readConfiguredTokenRef = () =>
    String(readVolatile(cfg.tokenRef, DEFAULTS.tokenRef) || DEFAULTS.tokenRef).trim()
  const isVoiceAsrEnabled = () =>
    Boolean(readVolatile(cfg.enableVoiceAsr, DEFAULTS.enableVoiceAsr))

  let baseUrl = readConfiguredBaseUrl()
  let token = readConfiguredAuthToken() || String(process.env.VRM_BOT_AUTH_TOKEN || '').trim()
  let voiceAsrEnabled = isVoiceAsrEnabled()

  function reloadBotConfigFromDisk(forceOverride = false) {
    const cfgPath = String(cfg.botConfigPath || '').trim()
    if (!cfgPath) return false
    try {
      const raw = JSON.parse(readFileSync(cfgPath, 'utf8'))
      const fileToken = String(raw.authToken ?? raw.auth_token ?? raw.token ?? '').trim()
      const fileAddr = String(raw.listenAddr ?? '').trim()
      let updated = false
      if (fileToken && (forceOverride || !token) && fileToken !== token) {
        token = fileToken
        updated = true
      }
      if (fileAddr) {
        const nextBaseUrl = `http://${fileAddr}`
        if ((forceOverride || !readConfiguredBaseUrl()) && nextBaseUrl !== baseUrl) {
          baseUrl = nextBaseUrl
          updated = true
        }
      }
      if (updated) log('已从 botConfigPath 同步最新配置:', baseUrl)
      return updated
    } catch (error) {
      warn('读取 botConfigPath 失败:', error?.message ?? error)
      return false
    }
  }
  if (!token && cfg.botConfigPath) {
    reloadBotConfigFromDisk(false)
  }

  async function resolveCredentialToken(ref) {
    if (!ref) return ''
    try {
      const creds = typeof ctx.get === 'function' ? ctx.get('credentials') : ctx.credentials
      if (!creds || typeof creds.resolve !== 'function') return ''
      const resolved = await creds.resolve(ref)
      return String(resolved?.value ?? '').trim()
    } catch (error) {
      warn('读取 DSH 凭据失败:', error?.message ?? error)
      return ''
    }
  }

  const httpUrl = path => `${baseUrl}${path}`
  const authHeaders = () => (token ? { authorization: `Bearer ${token}` } : {})
  const jsonHeaders = () => ({ 'content-type': 'application/json', ...authHeaders() })

  // ---- 运行状态 -------------------------------------------------------------
  // undefined 表示首次订阅，0 表示已知网关序号重置，需要补发新一轮保留的消息。
  let lastSeq
  let lastGatewayId = ''
  let selfPlayerId
  let roomId = 0
  let socket
  let reconnectTimer
  let heartbeatTimer
  let reconnectAttempt = 0
  let lastFrameAt = 0
  let lastAuthProbeAt = 0
  let authProbeNotified = false
  let stopped = false
  /** roomId -> { items: Array<{ line: string, kind: string, ts: number }>, timer, busyRetryTimer, lastVoiceActivityAt } */
  const pending = new Map()
  /** 因 Agent 繁忙而延后合并的 Session ID */
  const deferredSessions = new Set()
  /** turn/end 后短暂延迟触发的定时器集合 */
  const turnEndTimers = new Set()
  /** 已注入过的 session id -> true，用于 autoReplyViaRest 过滤。 */
  const injectedSessions = new Set()
  /** 最近一次 assistant 文本，按 session 记录。 */
  const lastAssistantText = new Map()
  /** 本回合是否由桥注入触发（决定 turn/end 时是否回写）。 */
  const awaitingReply = new Map()
  /** roomId -> Array<photoRecord> 尚未随下次消息注入的未读照片 */
  const unreadPhotosByRoom = new Map()
  /** 已消费过的 photoId（防止重连补发重复注入） */
  const consumedPhotoIds = new Set()
  /** 处于去抖等待/排队的 roomId 集合 */
  const thinkingRooms = new Set()
  /** 处于 Agent 推理回复中的 sessionKey 集合 */
  const thinkingSessions = new Set()
  let thinkingSent = false

  async function setBotThinking(active, text = '思考中') {
    if (!cfg.enableThinkingBubble) return
    if (!active && !thinkingSent) return
    thinkingSent = Boolean(active)
    try {
      const response = await fetch(httpUrl('/api/v1/bot/status'), {
        method: 'POST',
        headers: jsonHeaders(),
        body: JSON.stringify(
          active
            ? { thinking: true, text, ttlMs: 45000 }
            : { thinking: false }
        ),
        signal: AbortSignal.timeout(3000),
      })
      if (!response.ok && response.status !== 409) {
        warn('更新思考状态失败:', response.status)
      }
    } catch (error) {
      warn('更新思考状态异常:', error?.message ?? error)
    }
  }

  function clearThinkingIfIdle() {
    if (thinkingRooms.size === 0 && thinkingSessions.size === 0) {
      void setBotThinking(false)
    }
  }

  // ---- lastSeq 持久化 -------------------------------------------------------
  const statePath = String(cfg.stateFile || '')
  if (statePath) {
    try {
      const saved = JSON.parse(readFileSync(statePath, 'utf8'))
      if (Number.isSafeInteger(saved?.lastSeq) && saved.lastSeq >= 0) lastSeq = saved.lastSeq
      if (typeof saved?.gatewayId === 'string') lastGatewayId = saved.gatewayId
      if (Number.isFinite(saved?.roomId)) roomId = saved.roomId
    } catch { /* 首次运行没有存档 */ }
  }
  let lastPersistAt = 0
  function persistSeq(force = false) {
    if (!statePath || lastSeq === undefined) return
    const now = Date.now()
    if (!force && now - lastPersistAt < 2000) return
    lastPersistAt = now
    try {
      writeFileSync(statePath, JSON.stringify({ lastSeq, gatewayId: lastGatewayId, roomId, savedAt: now }))
    } catch (error) {
      warn('写 stateFile 失败:', error?.message ?? error)
    }
  }

  // ---- Session 路由 ---------------------------------------------------------
  function rootAgents() {
    const live = agents.list()
    const roots = live.filter(agent => !agent.session?.header?.parentSession)
    return roots.length > 0 ? roots : live
  }

  function pickAgent(forRoom) {
    if (cfg.sessionRouting === 'per_room') {
      const mapped = cfg.roomSessions?.[String(forRoom)]
      if (mapped) {
        const agent = agents.get(mapped)
        if (agent) return agent
        warn(`roomSessions[${forRoom}] 指向的 Session 不在线:`, mapped)
      } else if (!cfg.roomSessions?.[String(forRoom)]) {
        warnOnce(`room-${forRoom}`, `房间 ${forRoom} 未配置 roomSessions 映射，回退到默认 Session`)
      }
    }
    const sessionId = String(readVolatile(cfg.sessionId, '') || '')
    if (sessionId) {
      const chosen = agents.get(sessionId)
      if (chosen) return chosen
      warnOnce(`session-missing-${sessionId}`, '配置的 sessionId 不在线，回退到最新根 Agent')
    }
    const pool = rootAgents()
    return pool[pool.length - 1]
  }

  const warnedOnce = new Set()
  function warnOnce(key, ...args) {
    if (warnedOnce.has(key)) return
    warnedOnce.add(key)
    warn(...args)
  }

  // ---- 注入 -----------------------------------------------------------------
  function scheduleFlush(id, delayMs) {
    const buffer = pending.get(id)
    if (!buffer) return
    if (buffer.timer !== undefined) clearTimeout(buffer.timer)
    buffer.timer = setTimeout(() => {
      buffer.timer = undefined
      flushRoom(id)
    }, Math.max(0, delayMs))
  }

  function formatNearbyWorldContext(nearbyWorld) {
    if (!nearbyWorld || typeof nearbyWorld !== 'object') return ''
    const summary = String(nearbyWorld.summaryText ?? '').trim()
    if (summary) return `[附近空间语义] ${summary}`

    const parts = []
    if (Array.isArray(nearbyWorld.aroundSelf) && nearbyWorld.aroundSelf.length > 0) {
      const selfText = nearbyWorld.aroundSelf
        .map(it => {
          const label = it.semanticZh || it.semantic || it.id || '物体'
          const dir = it.direction ? `${it.direction}` : ''
          const dist = Number.isFinite(it.distance) ? `${it.distance.toFixed(1)}m` : ''
          return `${label}(${dir}${dist})`
        })
        .join('、')
      parts.push(`Bot附近: ${selfText}`)
    }
    if (Array.isArray(nearbyWorld.aroundSpeaker) && nearbyWorld.aroundSpeaker.length > 0) {
      const who = String(nearbyWorld.speakerName || '说话人').trim()
      const spText = nearbyWorld.aroundSpeaker
        .map(it => {
          const label = it.semanticZh || it.semantic || it.id || '物体'
          const dist = Number.isFinite(it.distance) ? `${it.distance.toFixed(1)}m` : ''
          return `${label}(${dist})`
        })
        .join('、')
      parts.push(`${who}附近: ${spText}`)
    }
    if (parts.length === 0) return ''
    return `[附近空间语义] ${parts.join(' | ')}`
  }

  function enqueueMessage(data, kind = 'chat', sourceTag = '') {
    const id = data?.roomId ?? roomId ?? 0
    const who = String(data?.name ?? `player ${data?.playerId ?? '?'}`)
    const seat = !data?.seatIndex ? '' : `, seat=#${data.seatIndex}`
    const text = String(data?.text ?? '').trim().slice(0, cfg.maxTextChars)
    if (!text) return
    const tag = sourceTag ? `[${sourceTag}] ` : ''
    const line = `${cfg.marker} #${id}] ${tag}${who} (playerId=${data?.playerId ?? '?'}${seat}): ${text}`

    const now = Date.now()
    const buffer = pending.get(id) ?? {
      items: [],
      timer: undefined,
      busyRetryTimer: undefined,
      lastVoiceActivityAt: 0,
    }
    buffer.items.push({ line, kind, ts: now, nearbyWorld: data?.nearbyWorld ?? null })
    const maxLines = Math.max(1, Number(cfg.maxPendingLines) || DEFAULTS.maxPendingLines)
    if (buffer.items.length > maxLines) {
      buffer.items.splice(0, buffer.items.length - maxLines)
    }
    if (kind === 'voice') {
      buffer.lastVoiceActivityAt = now
    }
    pending.set(id, buffer)
    thinkingRooms.add(id)
    void setBotThinking(true)

    const delay = kind === 'voice'
      ? Math.max(0, Number(cfg.voiceDebounceMs) || DEFAULTS.voiceDebounceMs)
      : Math.max(0, Number(cfg.debounceMs) || 0)
    scheduleFlush(id, delay)
  }

  function enqueueChat(data) {
    enqueueMessage(data, 'chat', '')
  }

  function flushRoom(id) {
    const buffer = pending.get(id)
    if (!buffer) return

    const now = Date.now()
    const maxVoiceAgeMs = Math.max(5000, Number(cfg.maxVoiceAgeMs) || DEFAULTS.maxVoiceAgeMs)
    buffer.items = buffer.items.filter(item => item.kind !== 'voice' || (now - item.ts) <= maxVoiceAgeMs)
    if (buffer.items.length === 0) {
      if (buffer.timer !== undefined) clearTimeout(buffer.timer)
      if (buffer.busyRetryTimer !== undefined) clearTimeout(buffer.busyRetryTimer)
      pending.delete(id)
      thinkingRooms.delete(id)
      clearThinkingIfIdle()
      return
    }

    const hasVoice = buffer.items.some(item => item.kind === 'voice')
    const voiceDebounceMs = Math.max(0, Number(cfg.voiceDebounceMs) || DEFAULTS.voiceDebounceMs)
    if (hasVoice && buffer.lastVoiceActivityAt > 0) {
      const remaining = (buffer.lastVoiceActivityAt + voiceDebounceMs) - now
      if (remaining > 25) {
        scheduleFlush(id, remaining)
        return
      }
    }

    const agent = pickAgent(id)
    if (!agent) {
      warn('房间消息到达，但没有可用的活跃 Agent')
      thinkingRooms.delete(id)
      clearThinkingIfIdle()
      return
    }
    const sessionId = agent.session?.id ?? agent.session?.header?.id
    if (agent.status && agent.status !== 'idle') {
      if (sessionId) deferredSessions.add(sessionId)
      if (buffer.busyRetryTimer === undefined) {
        buffer.busyRetryTimer = setTimeout(() => {
          buffer.busyRetryTimer = undefined
          flushRoom(id)
        }, 1500)
      }
      return
    }

    if (buffer.timer !== undefined) clearTimeout(buffer.timer)
    if (buffer.busyRetryTimer !== undefined) clearTimeout(buffer.busyRetryTimer)
    pending.delete(id)
    thinkingRooms.delete(id)
    if (sessionId) deferredSessions.delete(sessionId)
    const thinkingKey = sessionId || `room:${id}`
    thinkingSessions.add(thinkingKey)
    void setBotThinking(true)

    let text = buffer.items.map(item => item.line).join('\n')
    let latestNearbyWorld = null
    for (let i = buffer.items.length - 1; i >= 0; i -= 1) {
      if (buffer.items[i].nearbyWorld) {
        latestNearbyWorld = buffer.items[i].nearbyWorld
        break
      }
    }
    const spatialLine = formatNearbyWorldContext(latestNearbyWorld)
    if (spatialLine) {
      text += `\n${spatialLine}`
    }
    const unreadPhotos = cfg.enablePhotos ? consumeUnreadPhotos(id) : []
    const photoText = formatPhotosContext(unreadPhotos)
    if (photoText) {
      text += `\n${photoText}`
    }
    if (buffer.items.length > 1 && hasVoice) {
      text += '\n（以上为近期累积的房间对话记录，请结合前文上下文，优先针对最新一条发言回应。）'
    }
    const content = buildFollowupContent(text, unreadPhotos)
    try {
      try {
        agent.followup({
          id: randomUUID(),
          role: 'user',
          content,
          source: { kind: 'user' },
        })
      } catch (multimodalError) {
        if (content.length > 1) {
          warn('内联图片块未被当前模型/会话接受，已回退为纯文本+文件路径注入:', multimodalError?.message ?? multimodalError)
          agent.followup({
            id: randomUUID(),
            role: 'user',
            content: [{ type: 'text', text }],
            source: { kind: 'user' },
          })
        } else {
          throw multimodalError
        }
      }
      if (sessionId) {
        injectedSessions.add(sessionId)
        if (cfg.autoReplyViaRest) awaitingReply.set(sessionId, true)
      }
      log(`注入 room #${id} → session ${sessionId}`, `(${buffer.items.length} 条${unreadPhotos.length > 0 ? `, 附带${unreadPhotos.length}张照片` : ''})`)
    } catch (error) {
      thinkingSessions.delete(thinkingKey)
      clearThinkingIfIdle()
      warn('followup 失败:', error?.message ?? error)
    }
  }

  // ---- 玩家拍照缓存与上下文注入 ---------------------------------------------
  function enqueueUnreadPhoto(photo) {
    const photoId = String(photo?.id ?? '').trim()
    if (!photoId || photo?.consumed === true || consumedPhotoIds.has(photoId)) return
    const rid = Number.isFinite(photo?.roomId) ? photo.roomId : (roomId ?? 0)
    const list = unreadPhotosByRoom.get(rid) ?? []
    if (list.some(item => item.id === photoId)) return
    list.push(photo)
    if (list.length > 20) {
      list.splice(0, list.length - 20)
    }
    unreadPhotosByRoom.set(rid, list)
  }

  function consumeUnreadPhotos(forRoomId) {
    const rid = Number.isFinite(forRoomId) ? forRoomId : (roomId ?? 0)
    const list = unreadPhotosByRoom.get(rid)
    if (!list || list.length === 0) return []
    unreadPhotosByRoom.delete(rid)

    const ackIds = []
    for (const p of list) {
      if (p?.id) {
        consumedPhotoIds.add(p.id)
        ackIds.push(p.id)
      }
    }
    if (consumedPhotoIds.size > 400) {
      const drop = consumedPhotoIds.size - 200
      let count = 0
      for (const oldId of consumedPhotoIds) {
        consumedPhotoIds.delete(oldId)
        count += 1
        if (count >= drop) break
      }
    }
    if (ackIds.length > 0) {
      void ackPhotosOnGateway(ackIds)
    }

    const cap = Math.max(1, Number(cfg.maxPhotosPerTurn) || DEFAULTS.maxPhotosPerTurn)
    return list.length > cap ? list.slice(list.length - cap) : list
  }

  function formatPhotosContext(photos) {
    if (!Array.isArray(photos) || photos.length === 0) return ''
    const lines = photos.map((p, idx) => {
      const who = String(p?.name || `player ${p?.playerId ?? '?'}`).trim()
      const pid = p?.playerId ?? '?'
      const dims = p?.width > 0 && p?.height > 0 ? `${p.width}×${p.height}` : '未知分辨率'
      const tsStr = Number.isFinite(p?.timestamp) ? new Date(p.timestamp).toLocaleTimeString('zh-CN', { hour12: false }) : ''
      const filePath = String(p?.filePath ?? '').trim()
      const nearby = p?.nearbyWorld?.summaryText ? ` | 拍照时空间: ${p.nearbyWorld.summaryText}` : ''
      return `  ${idx + 1}. ${who} (playerId=${pid}${tsStr ? `, ${tsStr}` : ''}, ${dims}) → ${filePath || p?.downloadUrl || ''}${nearby}`
    })
    return `[玩家现场照片] 自上次交互以来收到 ${photos.length} 张玩家视角照片（尚未查看）：\n${lines.join('\n')}`
  }

  function buildFollowupContent(text, photos) {
    const content = [{ type: 'text', text }]
    if (!cfg.inlinePhotoBlocks || !Array.isArray(photos) || photos.length === 0) {
      return content
    }
    for (const p of photos) {
      const filePath = String(p?.filePath ?? '').trim()
      if (!filePath) continue
      try {
        const st = statSync(filePath)
        if (!st.isFile() || st.size <= 0 || st.size > 1536 * 1024) continue
        const b64 = readFileSync(filePath).toString('base64')
        content.push({
          type: 'image',
          data: b64,
          mimeType: p?.mimeType || 'image/jpeg',
        })
      } catch { /* 读取本地缓存图片失败时忽略，文本里仍有 filePath 与工具指引 */ }
    }
    return content
  }

  async function ackPhotosOnGateway(ids) {
    try {
      await fetch(httpUrl('/api/v1/bot/photos/ack'), {
        method: 'POST',
        headers: jsonHeaders(),
        body: JSON.stringify({ ids }),
        signal: AbortSignal.timeout(5000),
      })
    } catch { /* 网关暂不可达时本地 consumedPhotoIds 仍可防重 */ }
  }

  async function hydrateUnconsumedPhotos() {
    if (!cfg.enablePhotos) return
    try {
      const response = await fetch(httpUrl('/api/v1/bot/photos?unconsumed=true&limit=20'), {
        headers: authHeaders(),
        signal: AbortSignal.timeout(5000),
      })
      if (!response.ok) return
      const payload = await response.json()
      const list = Array.isArray(payload?.photos) ? payload.photos : []
      for (const p of list) {
        enqueueUnreadPhoto(p)
      }
      if (list.length > 0) {
        log(`已缓存 ${list.length} 张未读玩家照片，将在下次消息触发时注入`)
      }
    } catch { /* 忽略初始拉取失败 */ }
  }

  // ---- 出站 REST 回写 -------------------------------------------------------
  async function postReply(text) {
    const body = String(text ?? '').trim()
    if (!body) return
    try {
      const response = await fetch(httpUrl('/api/v1/bot/chat'), {
        method: 'POST',
        headers: jsonHeaders(),
        body: JSON.stringify({ text: body.slice(0, 500) }),
        signal: AbortSignal.timeout(15000),
      })
      if (response.status === 409) {
        warn('REST 回写失败：Bot 未进房 (409)')
        return
      }
      if (!response.ok) {
        warn('REST 回写失败:', response.status, (await response.text()).slice(0, 200))
      }
    } catch (error) {
      warn('REST 回写异常:', error?.message ?? error)
    }
  }

  // ---- 帧处理 ---------------------------------------------------------------
  function handleChatFrame(frame) {
    if (frame.topic !== 'chat') return
    const data = frame.data ?? {}
    // 进房或换房后 Bot ID 可能变化；消息自己的标记优先于握手时的 ID。
    if (data.isSelf ?? (selfPlayerId > 0 && data.playerId === selfPlayerId)) return
    if (Number.isSafeInteger(frame.seq) && frame.seq > 0) {
      if (lastSeq !== undefined && frame.seq <= lastSeq) return
      lastSeq = frame.seq
      persistSeq()
    }
    if (data.roomId !== undefined) roomId = data.roomId
    enqueueChat(data)
  }

  function handleVoiceTranscriptFrame(frame) {
    if (!isVoiceAsrEnabled() || frame.topic !== 'voice_asr') return
    const data = frame.data ?? {}
    if (data.isSelf ?? (selfPlayerId > 0 && data.playerId === selfPlayerId)) return
    if (Number.isSafeInteger(frame.seq) && frame.seq > 0) {
      if (lastSeq !== undefined && frame.seq <= lastSeq) return
      lastSeq = frame.seq
      persistSeq()
    }
    if (data.roomId !== undefined) roomId = data.roomId
    enqueueMessage(data, 'voice', '语音')
  }

  function handleVoicePartialFrame(frame) {
    if (!isVoiceAsrEnabled() || frame.topic !== 'voice_asr') return
    const data = frame.data ?? {}
    if (data.isSelf ?? (selfPlayerId > 0 && data.playerId === selfPlayerId)) return
    const id = data?.roomId ?? roomId ?? 0
    const buffer = pending.get(id)
    if (!buffer || buffer.items.length === 0) return
    buffer.lastVoiceActivityAt = Date.now()
    scheduleFlush(id, Math.max(0, Number(cfg.voiceDebounceMs) || DEFAULTS.voiceDebounceMs))
  }

  function handlePhotoFrame(frame) {
    if (!cfg.enablePhotos || frame.topic !== 'photo') return
    const data = frame.data ?? {}
    if (selfPlayerId > 0 && data.playerId === selfPlayerId) return
    if (Number.isSafeInteger(frame.seq) && frame.seq > 0) {
      if (lastSeq !== undefined && frame.seq <= lastSeq) return
      lastSeq = frame.seq
      persistSeq()
    }
    if (data.roomId !== undefined) roomId = data.roomId
    // 仅暂存为未读图片上下文，等待下一次玩家文字或语音消息触发时一并投入，不主动唤醒。
    enqueueUnreadPhoto(data)
    log(`收到未读现场照片 ${data.id ?? '?'} 来自 ${data.name ?? data.playerId ?? '?'} (room #${data.roomId ?? roomId ?? 0})`)
  }

  function handleFrame(raw, ws) {
    lastFrameAt = Date.now()
    let frame
    try { frame = JSON.parse(raw) } catch { return }
    switch (frame?.type) {
      case 'hello': {
        const data = frame.data ?? {}
        reconnectAttempt = 0
        authProbeNotified = false
        const serverSeq = data.lastSeq
        const serverGatewayId = typeof data.gatewayId === 'string' ? data.gatewayId : ''
        const restarted = data.seqReset === true ||
          (Boolean(lastGatewayId) && Boolean(serverGatewayId) && serverGatewayId !== lastGatewayId)

        if (restarted) {
          log(`检测到 Bot 网关已重启 (${lastGatewayId || 'unknown'} → ${serverGatewayId || 'unknown'})`)
          lastGatewayId = serverGatewayId
          if (!data.seqReset && Number.isSafeInteger(lastSeq) && lastSeq > 0) {
            lastSeq = 0
            persistSeq(true)
            ws.close()
            return
          }
          if (Number.isSafeInteger(serverSeq) && serverSeq >= 0) {
            // 服务端若已按重启策略补发，先归零游标依次接收，否则直接推进至 serverSeq。
            lastSeq = (data.replayed ?? 0) > 0 ? 0 : serverSeq
            persistSeq(true)
          } else {
            lastSeq = 0
            persistSeq(true)
          }
        } else {
          if (serverGatewayId) lastGatewayId = serverGatewayId
          if (Number.isSafeInteger(serverSeq) && serverSeq >= 0) {
            if (lastSeq !== undefined && serverSeq < lastSeq) {
              warn(`网关事件序号回退 ${lastSeq} → ${serverSeq}，从 0 重连补发`)
              lastSeq = 0
              persistSeq(true)
              ws.close()
              return
            }
            // hello 在补发消息之前发送，只有没有补发时才可直接推进游标。
            if (lastSeq === undefined || data.replayed === 0) {
              lastSeq = serverSeq
              persistSeq()
            }
          }
        }
        selfPlayerId = Number.isFinite(data.selfPlayerId) ? data.selfPlayerId : 0
        roomId = Number.isFinite(data.roomId) ? data.roomId : roomId
        log(`已连接 room #${roomId}`, `selfPlayerId=${selfPlayerId}`, `lastSeq=${lastSeq}`,
          `gatewayId=${lastGatewayId || '-'}`, `replayed=${data.replayed ?? 0}`, `topics=${(data.topics ?? []).join(',')}`)
        if (data.truncated === true) {
          warn('网关已覆盖部分断线消息，将接收仍保留的补发记录')
        }
        if (cfg.logRoomState) void logRoomState()
        if (cfg.enablePhotos) void hydrateUnconsumedPhotos()
        void logAgents()
        return
      }
      case 'chat':
        handleChatFrame(frame)
        return
      case 'voice_transcript':
        handleVoiceTranscriptFrame(frame)
        return
      case 'voice_partial':
        handleVoicePartialFrame(frame)
        return
      case 'player_photo':
        handlePhotoFrame(frame)
        return
      case 'lagged': {
        const dropped = frame.data?.dropped ?? '?'
        // 从最后处理的序号重连，补发与实时消息通过同一个有序连接进入。
        warn(`事件过载，网关丢弃 ${dropped} 条，从当前游标重连补发`)
        ws.close()
        return
      }
      case 'pong':
        return
      default:
        return
    }
  }

  function logAgents() {
    try {
      const live = agents.list()
      const roots = live.filter(agent => !agent.session?.header?.parentSession)
      const names = roots.map(agent => `${agent.session?.id ?? '?'}[${agent.status}]`)
      log(`活跃 Agent ${live.length} 个（根 ${roots.length}）:`, names.join(' ') || '无')
    } catch (error) {
      warn('枚举 Agent 失败:', error?.message ?? error)
    }
  }

  async function logRoomState() {    try {
      const response = await fetch(httpUrl('/api/v1/bot/state?chatLimit=10'), {
        headers: authHeaders(), signal: AbortSignal.timeout(10000),
      })
      if (!response.ok) return
      const state = await response.json()
      const room = state?.room ?? {}
      const players = (state?.players ?? []).map(p => `${p.name}#${p.playerId}`).join(', ')
      log(`房间 ${room.name ?? '?'} (#${room.roomId ?? '?'})`,
        `在线: ${players || '无其他玩家'}`,
        `空位: ${(room.freeSeats ?? []).join(',') || '无'}`)
    } catch { /* 状态接口失败不影响聊天链路 */ }
  }

  // ---- WebSocket 生命周期 ---------------------------------------------------
  function scheduleReconnect() {
    if (stopped) return
    const delay = RECONNECT_DELAYS[Math.min(reconnectAttempt, RECONNECT_DELAYS.length - 1)]
    reconnectAttempt += 1
    log(`${delay} ms 后重连（第 ${reconnectAttempt} 次，lastSeq=${lastSeq ?? '未初始化'}）`)
    reconnectTimer = setTimeout(connect, delay)
  }

  function teardownSocket() {
    if (heartbeatTimer !== undefined) {
      clearInterval(heartbeatTimer)
      heartbeatTimer = undefined
    }
    const current = socket
    socket = undefined
    if (current) {
      try { current.close() } catch { /* 已关闭 */ }
    }
  }

  let configSyncChain = Promise.resolve()
  function syncRuntimeConfig({ reconnect = false, logMissingToken = false } = {}) {
    configSyncChain = configSyncChain.then(async () => {
      if (stopped) return false
      const prevBaseUrl = baseUrl
      const prevToken = token
      const prevVoiceAsr = voiceAsrEnabled

      const nextBaseUrl = readConfiguredBaseUrl()
      const nextVoiceAsr = isVoiceAsrEnabled()
      let nextToken = readConfiguredAuthToken()
      if (!nextToken) {
        nextToken = await resolveCredentialToken(readConfiguredTokenRef())
      }
      if (!nextToken) {
        nextToken = String(process.env.VRM_BOT_AUTH_TOKEN || '').trim()
      }
      if (stopped) return false

      baseUrl = nextBaseUrl
      token = nextToken
      voiceAsrEnabled = nextVoiceAsr
      if (!token && cfg.botConfigPath) {
        reloadBotConfigFromDisk(false)
      }

      const changed = baseUrl !== prevBaseUrl || token !== prevToken || voiceAsrEnabled !== prevVoiceAsr
      if (logMissingToken && !token) {
        warn('未配置 authToken 或 DSH 凭据，请求可能被 401 拒绝')
      }
      if (reconnect && changed) {
        log('检测到配置更新，重连 Bot 网关:', baseUrl, `voiceAsr=${voiceAsrEnabled}`)
        reconnectAttempt = 0
        authProbeNotified = false
        if (reconnectTimer !== undefined) {
          clearTimeout(reconnectTimer)
          reconnectTimer = undefined
        }
        teardownSocket()
        connect()
      }
      return changed
    }).catch(error => {
      warn('同步运行时配置失败:', error?.message ?? error)
      return false
    })
    return configSyncChain
  }

  async function probeAuthError() {
    const now = Date.now()
    if (now - lastAuthProbeAt < 30000) return
    lastAuthProbeAt = now
    try {
      const response = await fetch(httpUrl('/api/v1/bot/state?chatLimit=0'), {
        headers: authHeaders(),
        signal: AbortSignal.timeout(3000),
      })
      if (response.status === 401) {
        if (!authProbeNotified) {
          authProbeNotified = true
          warn('Bot 网关鉴权失败 (HTTP 401)：当前 authToken 与 bot_config.json 不一致，请在 设置 → VRM Bridge 更新 Token 或配置 botConfigPath')
        }
        reloadBotConfigFromDisk(true)
        void syncRuntimeConfig({ reconnect: true })
      }
    } catch { /* 网关尚未监听，忽略 */ }
  }

  function connect() {
    if (stopped) return
    if (reconnectTimer !== undefined) {
      clearTimeout(reconnectTimer)
      reconnectTimer = undefined
    }
    if (socket) teardownSocket()
    const url = new URL('/api/v1/bot/ws', baseUrl)
    url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:'
    const topics = [
      'chat',
      voiceAsrEnabled ? 'voice_asr' : '',
      cfg.enablePhotos ? 'photo' : '',
    ].filter(Boolean).join(',')
    url.searchParams.set('topics', topics)
    url.searchParams.set('excludeSelf', 'true')
    if (lastSeq !== undefined) {
      url.searchParams.set('sinceSeq', String(lastSeq))
      if (lastGatewayId) url.searchParams.set('gatewayId', lastGatewayId)
    }
    // Node 内置 WebSocket 与浏览器 API 一致，不能自定义请求头，因此用 spec 允许的查询参数传递 token。
    if (token) url.searchParams.set('token', token)

    let ws
    try {
      ws = new WebSocket(url.toString())
    } catch (error) {
      warn('创建 WebSocket 失败:', error?.message ?? error)
      scheduleReconnect()
      return
    }
    socket = ws
    lastFrameAt = Date.now()

    ws.addEventListener('open', () => {
      log('WebSocket 已建立', url.origin + url.pathname)
      if (heartbeatTimer !== undefined) clearInterval(heartbeatTimer)
      heartbeatTimer = setInterval(() => {
        if (!socket) return
        // 长时间没有任何帧（含 pong）说明连接已僵死，主动重连。
        if (Date.now() - lastFrameAt > Math.max(10000, Number(cfg.heartbeatMs) * 2.5)) {
          warn('心跳超时，主动断开重连')
          try { socket.close() } catch { /* 忽略 */ }
          return
        }
        try { socket.send(JSON.stringify({ type: 'ping' })) } catch { /* 关闭中 */ }
      }, Math.max(5000, Number(cfg.heartbeatMs) || 25000))
    })

    ws.addEventListener('message', event => {
      if (socket !== ws || ws.readyState !== WebSocket.OPEN) return
      const raw = typeof event.data === 'string' ? event.data : Buffer.from(event.data).toString('utf8')
      handleFrame(raw, ws)
    })

    ws.addEventListener('close', event => {
      if (socket !== ws) return
      socket = undefined
      if (heartbeatTimer !== undefined) {
        clearInterval(heartbeatTimer)
        heartbeatTimer = undefined
      }
      if (stopped) return
      log(`连接关闭 code=${event.code}${event.reason ? ` reason=${event.reason}` : ''}`)
      if (event.code === 1006) void probeAuthError()
      scheduleReconnect()
    })

    ws.addEventListener('error', event => {
      const detail = event?.error?.message ?? event?.message ?? 'unknown'
      warn('WebSocket 错误:', detail)
    })
  }

  // ---- 会话事件监听（turn/end 释放延后合并 + autoReplyViaRest） ----------------
  ctx.on('session/event', (session, event) => {
    const sessionId = session?.id
    if (!sessionId) return
    if (cfg.autoReplyViaRest && injectedSessions.has(sessionId)) {
      if (event?.type === 'assistant/message') {
        const blocks = event.message?.content ?? []
        const text = blocks.filter(block => block?.type === 'text').map(block => block.text).join('\n')
        if (text.trim()) lastAssistantText.set(sessionId, text)
        return
      }
      if (event?.type === 'turn/end' && awaitingReply.get(sessionId)) {
        awaitingReply.delete(sessionId)
        const text = lastAssistantText.get(sessionId)
        lastAssistantText.delete(sessionId)
        if (text) void postReply(text)
      }
    }
    if (event?.type === 'turn/end' && (injectedSessions.has(sessionId) || deferredSessions.has(sessionId) || thinkingSessions.has(sessionId))) {
      thinkingSessions.delete(sessionId)
      clearThinkingIfIdle()
      const timer = setTimeout(() => {
        turnEndTimers.delete(timer)
        if (stopped) return
        for (const id of [...pending.keys()]) {
          const agent = pickAgent(id)
          const targetId = agent?.session?.id ?? agent?.session?.header?.id
          if (!targetId || targetId === sessionId) flushRoom(id)
        }
      }, 150)
      turnEndTimers.add(timer)
    }
  })

  // ---- 生命周期托管 ---------------------------------------------------------
  ctx.effect(() => () => {
    stopped = true
    log('正在关闭桥')
    if (reconnectTimer !== undefined) clearTimeout(reconnectTimer)
    for (const timer of turnEndTimers) {
      clearTimeout(timer)
    }
    turnEndTimers.clear()
    for (const [id, buffer] of pending) {
      if (buffer.timer !== undefined) clearTimeout(buffer.timer)
      if (buffer.busyRetryTimer !== undefined) clearTimeout(buffer.busyRetryTimer)
      pending.delete(id)
    }
    thinkingRooms.clear()
    thinkingSessions.clear()
    void setBotThinking(false)
    teardownSocket()
    persistSeq(true)
  })

  ctx.on('loader/volatile-update', () => {
    void syncRuntimeConfig({ reconnect: true })
  })
  ctx.on('credentials/reference-updated', ref => {
    if (ref === readConfiguredTokenRef()) {
      void syncRuntimeConfig({ reconnect: true })
    }
  })

  void syncRuntimeConfig({ reconnect: false, logMissingToken: true }).then(() => {
    if (!stopped) connect()
  })

  // ---- 系统提示词 -----------------------------------------------------------
  if (cfg.promptSection && ctx.systemPrompt) {
    const guidance = cfg.autoReplyViaRest
      ? [
        `以 \`${cfg.marker}\` 开头的消息来自 VRM 房间里的真人玩家，不是 DSH 聊天框。`,
        '若当前处于 XR 扫描空间，收到的消息会自动附带 `[附近空间语义]` 上下文（列出 Bot 与说话人附近的物体、方位与距离）；',
        '若玩家此前用 PICO 拍了现场照片，本轮消息会附带 `[玩家现场照片]` 上下文与本地 `.jpg` 路径，可优先用视觉工具 `vision_glance` 查看图片，或调 `mcp__vrm-bot__vrm_bot_get_photos` 查看；',
        '需要完整空间布局、家具/门窗精确坐标或尺寸时，可调用 mcp__vrm-bot__vrm_bot_get_world_semantics。',
        '本插件会自动把你这轮的最终文本回复发回房间（最长 500 字符），所以普通对话不要再调 mcp__vrm-bot__vrm_bot_send_chat，避免重复发言；',
        '需要动作、表情、移动等非文本反馈时，照常调用对应的 mcp__vrm-bot__ 工具。',
      ]
      : [
        `以 \`${cfg.marker}\` 开头的消息来自 VRM 房间里的真人玩家，不是 DSH 聊天框。`,
        '若当前处于 XR 扫描空间，收到的消息会自动附带 `[附近空间语义]` 上下文；',
        '若附带了 `[玩家现场照片]`，可通过 `vision_glance` 查看对应的本地 `.jpg` 路径或调 `mcp__vrm-bot__vrm_bot_get_photos` 获取；',
        '需要完整空间家具/门窗/房间边界坐标时，可调用 mcp__vrm-bot__vrm_bot_get_world_semantics。',
        '请在房间里用 mcp__vrm-bot__vrm_bot_send_chat 回复（最长 500 字符），使用玩家所用的语言，',
        '并把 DSH 侧的回复压缩成一行说明你发了什么。需要房间/位置/玩家信息时先调 mcp__vrm-bot__vrm_bot_get_state。',
      ]
    ctx.systemPrompt.section({
      name: 'vrm-bot-bridge',
      order: 620,
      interpolate: false,
      text: guidance.join(' '),
    })
  }
}
