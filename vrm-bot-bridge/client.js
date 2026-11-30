window.__ModuleLoader__.load({
  id: '@local/vrm-bot-bridge',
  factory(require) {
    const React = require('react')
    const h = React.createElement

    const NS = 'vrm.botBridge'
    const ENTRY = 'vrm-bot-bridge'
    const MCP_ENTRY = 'vrm-bot-mcp'
    const MCP_TOKEN_REF = 'VRM_BOT_MCP_TOKEN'
    const MCP_ALT_TOKEN_REF = 'VRM_BOT_MCP_ALT_TOKEN'

    const dictionaries = {
      en: {
        nav: 'VRM Bridge',
        title: 'Room chat binding',
        intro: 'Chat written by other players in the VRM room is delivered to this session as a new turn.',
        bound: 'Bound to',
        following: 'Not bound — currently the newest root agent receives room chat.',
        session: 'Session',
        save: 'Save',
        saving: 'Saving…',
        saved: 'Saved.',
        failed: 'The host refused the change.',
        saveBusy: 'A save is already in progress.',
        sessionFailed: 'MCP settings saved. Could not save the session binding.',
        loading: 'Loading settings…',
        unavailable: 'Configuration is not editable from this page.',
        running: 'running',
        empty: 'No sessions available yet.',
        select: 'Follow the newest session',
        mcpTitle: 'MCP connection',
        mcpUrl: 'MCP endpoint',
        mcpToken: 'MCP token',
        tokenConfigured: 'Token saved. Enter a new token to replace it.',
        tokenMissing: 'Enter the token from your VRMLanServer bot settings.',
        tokenReadOnly: 'This token is managed by the host.',
        tokenUnavailable: 'Could not read the token status.',
        invalidUrl: 'Enter an HTTP or HTTPS endpoint.',
        voiceAsr: 'Forward room voice transcripts (voice_asr)',
      },
      zh: {
        nav: 'VRM Bridge',
        title: '房间聊天绑定',
        intro: '房间里其他玩家发的消息会作为新回合投递到这个会话。',
        bound: '已绑定',
        following: '未绑定 — 当前由最新的根 Agent 接收房间聊天。',
        session: '会话',
        save: '保存',
        saving: '保存中…',
        saved: '已保存。',
        failed: 'Host 拒绝了这次修改。',
        saveBusy: '已有设置正在保存。',
        sessionFailed: 'MCP 设置已保存，会话绑定保存失败。',
        loading: '正在读取设置…',
        unavailable: '这个入口目前不能在这里编辑。',
        running: '运行中',
        empty: '还没有可用会话。',
        select: '跟随最新会话',
        mcpTitle: 'MCP 连接',
        mcpUrl: 'MCP 服务地址',
        mcpToken: 'MCP Token',
        tokenConfigured: '已保存 Token。输入新 Token 即可替换。',
        tokenMissing: '输入 VRMLanServer 机器人配置中的 Token。',
        tokenReadOnly: '此 Token 由 DSH 主机管理。',
        tokenUnavailable: '读取 Token 状态失败。',
        invalidUrl: '请输入 HTTP 或 HTTPS 服务地址。',
        voiceAsr: '转发房间语音转写消息 (voice_asr)',
      },
    }

    function useSnapshot(source) {
      const subscribe = React.useCallback(listener => source.subscribe(listener), [source])
      const read = React.useCallback(() => source.getSnapshot(), [source])
      return React.useSyncExternalStore(subscribe, read)
    }

    const boxStyle = {
      display: 'flex',
      flexDirection: 'column',
      gap: '10px',
      maxWidth: '560px',
      fontSize: '13px',
      lineHeight: 1.5,
    }
    const optionStyle = {
      backgroundColor: 'var(--dsw-alias-bg-layer-2, Canvas)',
      color: 'var(--dsw-alias-label-primary, CanvasText)',
    }
    const controlStyle = {
      ...optionStyle,
      minWidth: '220px',
      padding: '6px 8px',
      borderRadius: '6px',
      border: '1px solid currentColor',
      font: 'inherit',
    }
    const buttonStyle = {
      padding: '6px 12px',
      borderRadius: '6px',
      border: '1px solid currentColor',
      background: 'transparent',
      color: 'inherit',
      font: 'inherit',
      cursor: 'pointer',
    }
    const hintStyle = { opacity: 0.7, fontSize: '12px' }

    function BridgeSettings({ t, bridgeForm, mcpForm, sessions, credentials, runSave }) {
      const bridge = useSnapshot(bridgeForm)
      const mcp = useSnapshot(mcpForm)
      const list = useSnapshot(sessions)
      const [sessionDraft, setSessionDraft] = React.useState(undefined)
      const [voiceAsrDraft, setVoiceAsrDraft] = React.useState(undefined)
      const [urlDraft, setUrlDraft] = React.useState(undefined)
      const [tokenDraft, setTokenDraft] = React.useState('')
      const [credential, setCredential] = React.useState(undefined)
      const [status, setStatus] = React.useState('')
      const sessionId = React.useId()
      const voiceAsrId = React.useId()
      const urlId = React.useId()
      const tokenId = React.useId()

      const tokenRef = mcp.value?.tokenRef ?? MCP_TOKEN_REF
      React.useEffect(() => {
        let cancelled = false
        credentials.describe([tokenRef]).then(result => {
          const info = result.ok ? result.value[tokenRef] ?? null : null
          if (!cancelled) setCredential({ ref: tokenRef, info })
        }).catch(() => {
          if (!cancelled) setCredential({ ref: tokenRef, info: null })
        })
        return () => { cancelled = true }
      }, [credentials, tokenRef])

      const tokenInfo = credential?.ref === tokenRef ? credential.info : undefined
      const bridgeWritable = bridge.status === 'ready' && bridge.writable
      const mcpWritable = mcp.status === 'ready' && mcp.writable
      const current = bridge.value?.sessionId ?? ''
      const selected = sessionDraft ?? current
      const currentVoiceAsr = bridge.value?.enableVoiceAsr !== false
      const nextVoiceAsr = voiceAsrDraft ?? currentVoiceAsr
      const currentName = list.byId[current]?.displayTitle || current
      const url = mcp.value?.url ?? ''
      const nextUrl = (urlDraft ?? url).trim()
      const token = tokenDraft.trim()
      const sessionChanged = bridgeWritable && selected !== current
      const voiceAsrChanged = bridgeWritable && nextVoiceAsr !== currentVoiceAsr
      const urlChanged = mcpWritable && nextUrl !== url
      const tokenChanged = mcpWritable && tokenInfo?.writable && Boolean(token)
      const saving = status === 'saving'

      async function save(event) {
        event.preventDefault()
        if (saving || !(sessionChanged || voiceAsrChanged || urlChanged || tokenChanged)) return

        let endpoint
        let bridgeBaseUrl
        if (urlChanged) {
          try {
            const parsed = new URL(nextUrl)
            if (!['http:', 'https:'].includes(parsed.protocol) || parsed.username || parsed.password || parsed.hash) {
              setStatus('invalidUrl')
              return
            }
            endpoint = parsed.href
            const cleanPath = parsed.pathname.replace(/\/+$/, '')
            if (cleanPath === '/mcp') {
              bridgeBaseUrl = parsed.origin
            } else if (cleanPath.endsWith('/mcp')) {
              bridgeBaseUrl = `${parsed.origin}${cleanPath.slice(0, -4)}`
            } else {
              bridgeBaseUrl = `${parsed.origin}${cleanPath}`
            }
          } catch {
            setStatus('invalidUrl')
            return
          }
        }

        setStatus('saving')
        let mcpSaved = false
        let nextRef = tokenRef
        try {
          const started = await runSave(async () => {
            if (urlChanged || tokenChanged) {
              // Stage a new token before switching endpoints. Neither endpoint receives the other's token.
              nextRef = urlChanged && tokenChanged
                ? tokenRef === MCP_TOKEN_REF ? MCP_ALT_TOKEN_REF : MCP_TOKEN_REF
                : tokenRef
              if (tokenChanged) {
                const result = await credentials.set(nextRef, token)
                if (!result.ok) throw new Error('Credential write refused')
              }
              if (urlChanged) {
                const ops = [{ op: 'set', path: ['url'], value: endpoint }]
                if (nextRef !== tokenRef) ops.push({ op: 'set', path: ['tokenRef'], value: nextRef })
                if (!await mcpForm.mutate(ops, mcp.revision)) throw new Error('MCP configuration write refused')
              }
              mcpSaved = true
              if (urlChanged) setUrlDraft(undefined)
              if (tokenChanged) {
                setTokenDraft('')
                setCredential({ ref: nextRef, info: { configured: true, writable: true } })
              }
            }
            if (bridgeWritable) {
              const latestBridge = bridgeForm.getSnapshot()
              const bridgeOps = []
              if (urlChanged && bridgeBaseUrl) {
                bridgeOps.push({ op: 'set', path: ['baseUrl'], value: bridgeBaseUrl })
              }
              if (tokenChanged) {
                const currentBridgeTokenRef = latestBridge?.value?.tokenRef ?? bridge.value?.tokenRef ?? MCP_TOKEN_REF
                if (nextRef !== currentBridgeTokenRef) {
                  bridgeOps.push({ op: 'set', path: ['tokenRef'], value: nextRef })
                }
                bridgeOps.push({ op: 'set', path: ['authToken'], value: '' })
              }
              if (sessionChanged) {
                bridgeOps.push(
                  selected || bridge.base?.sessionId
                    ? { op: 'set', path: ['sessionId'], value: selected }
                    : { op: 'unset', path: ['sessionId'] }
                )
              }
              if (voiceAsrChanged) {
                bridgeOps.push({ op: 'set', path: ['enableVoiceAsr'], value: nextVoiceAsr })
              }
              if (bridgeOps.length > 0) {
                const rev = latestBridge?.revision ?? bridge.revision
                if (!await bridgeForm.mutate(bridgeOps, rev)) throw new Error('Session binding write refused')
                if (sessionChanged) setSessionDraft(undefined)
                if (voiceAsrChanged) setVoiceAsrDraft(undefined)
              }
            }
          })
          setStatus(started ? 'saved' : 'saveBusy')
        } catch (error) {
          console.error('[vrm-bot-bridge] save failed:', error)
          setStatus(mcpSaved ? 'sessionFailed' : 'failed')
        }
      }

      const rows = list.ids.map(id => list.byId[id])
        .filter(row => row && row.origin !== 'subagent')
        .sort((a, b) => b.updatedAt - a.updatedAt)
      const options = [h('option', { key: '', value: '', style: optionStyle }, t(rows.length || current ? 'select' : 'empty'))]
      if (current && !rows.some(row => row.id === current)) {
        options.push(h('option', { key: current, value: current, style: optionStyle }, currentName))
      }
      for (const row of rows) {
        const label = `${row.displayTitle || row.id}${row.running ? ` · ${t('running')}` : ''}`
        options.push(h('option', { key: row.id, value: row.id, style: optionStyle }, label))
      }

      const tokenHint = tokenInfo === null ? 'tokenUnavailable'
        : !tokenInfo ? 'loading'
        : !tokenInfo.writable ? 'tokenReadOnly'
        : tokenInfo.configured ? 'tokenConfigured' : 'tokenMissing'
      const hint = key => h('div', { style: hintStyle }, t(key))
      const title = key => h('div', { style: { fontWeight: 600 } }, t(key))

      return h('form', { onSubmit: save, noValidate: true, style: { ...boxStyle, gap: '24px' } },
        h('section', { style: boxStyle },
          title('title'),
          hint('intro'),
          bridgeWritable ? h(React.Fragment, null,
            h('div', { style: hintStyle }, current ? `${t('bound')}: ${currentName}` : t('following')),
            h('label', { htmlFor: sessionId }, t('session')),
            h('div', null, h('select', {
              id: sessionId,
              style: controlStyle,
              value: selected,
              disabled: saving || (!rows.length && !current),
              onChange: event => { setSessionDraft(event.target.value); setStatus('') },
            }, ...options)),
            h('label', { htmlFor: voiceAsrId, style: { display: 'flex', alignItems: 'center', gap: '8px', cursor: 'pointer' } },
              h('input', {
                id: voiceAsrId,
                type: 'checkbox',
                checked: nextVoiceAsr,
                disabled: saving,
                onChange: event => { setVoiceAsrDraft(event.target.checked); setStatus('') },
              }),
              h('span', null, t('voiceAsr')),
            ),
          ) : hint(bridge.status === 'loading' ? 'loading' : 'unavailable'),
        ),
        h('section', { style: boxStyle },
          title('mcpTitle'),
          mcpWritable ? h(React.Fragment, null,
            h('label', { htmlFor: urlId }, t('mcpUrl')),
            h('input', {
              id: urlId,
              type: 'url',
              spellCheck: false,
              style: controlStyle,
              value: urlDraft ?? url,
              disabled: saving,
              onChange: event => { setUrlDraft(event.target.value); setStatus('') },
            }),
            h('label', { htmlFor: tokenId }, t('mcpToken')),
            h('input', {
              id: tokenId,
              type: 'password',
              autoComplete: 'new-password',
              spellCheck: false,
              style: controlStyle,
              value: tokenDraft,
              disabled: saving || !tokenInfo?.writable,
              onChange: event => { setTokenDraft(event.target.value); setStatus('') },
            }),
            hint(tokenHint),
          ) : hint(mcp.status === 'loading' ? 'loading' : 'unavailable'),
        ),
        h('div', { style: { display: 'flex', gap: '8px', alignItems: 'center', flexWrap: 'wrap' } },
          h('button', {
            type: 'submit',
            style: buttonStyle,
            disabled: saving || !(sessionChanged || voiceAsrChanged || urlChanged || tokenChanged),
          }, t(saving ? 'saving' : 'save')),
          status && !saving ? h('span', { role: 'status', style: hintStyle }, t(status)) : null,
        ),
      )
    }
    return {
      inject: ['slots', 'configForms', 'sessions', 'locale', 'remote', 'remote.credentials'],
      apply(ctx) {
        ctx.effect(() => ctx.locale.register(NS, dictionaries), 'vrm-bot-bridge: settings dictionaries')
        const t = ctx.locale.bind(NS)
        const credentials = ctx.remote.credentials
        let saveInProgress = false
        async function runSave(commit) {
          if (saveInProgress) return false
          saveInProgress = true
          try {
            await commit()
            return true
          } finally {
            saveInProgress = false
          }
        }
        const renderSettings = () => h(BridgeSettings, {
          t,
          bridgeForm: ctx.configForms.get(ENTRY),
          mcpForm: ctx.configForms.get(MCP_ENTRY),
          sessions: ctx.sessions.list,
          credentials,
          runSave,
        })

        ctx.slots.inject('settings.section', () => ctx.slots.register({
          name: 'settings.section',
          id: ENTRY,
          label: () => t('nav'),
          order: 50,
          locale: NS,
        }, renderSettings))

        ctx.slots.inject('plugins.bundle.config', () => ctx.slots.register({
          name: 'plugins.bundle.config',
          key: '@local/vrm-bot-bridge',
          locale: NS,
        }, renderSettings))
      },
    }
  },
})
