// /finish —— 删除当前 session 并智能退出。
//
// 行为（2026-11-21 与作者定稿）：
//   1. 不弹确认框：命令名即意图；本机 octl 影子库（shadow.db）保全被删线全史。
//   2. BUSY 保护：server 的 DELETE /api/session/{id} 不拒绝执行中的线
//      （openapi 实测仅 204/400/401/404），客户端必须拦。
//   3. 智能退出：还有别的 tab 就只关当前 tab；只剩当前 tab（或 tabs 关闭）→ 退出 TUI。
//
// server 端删除为级联（子 session 一并删除）。
import { Plugin } from "@opencode/plugin/tui"

export default Plugin.define({
  id: "octl.finish",
  setup(context) {
    context.keymap.layer(() => ({
      mode: "global",
      commands: [
        {
          id: "octl.finish",
          title: "Finish: 删除当前 session 并退出",
          slash: { name: "finish" },
          run: async () => {
            // ── 1. 前置：必须在一个 session 路由里（home 屏没有"当前 session"）──
            const route = context.ui.router.current() as
              | { type?: string; sessionID?: string }
              | undefined
            const sid = route?.type === "session" ? route.sessionID : undefined
            if (!sid) {
              context.ui.toast.show({
                message: "/finish 需要先进入一个 session",
                variant: "error",
              })
              return
            }

            // ── 2. BUSY 保护：执行中不删，先打断或等完成 ──
            // status() 返回形状未在文档写死（string 或 {status}），两种都容忍。
            // 执行态字面量实测为 "running"（openapi enum 的 "busy" 与 TUI 数据层
            // 用词不一致），两个都拦。
            const raw = context.data.session.status(sid)
            const st =
              typeof raw === "string"
                ? raw
                : (raw as { status?: string } | undefined)?.status
            const stl = st?.toLowerCase()
            if (stl === "running" || stl === "busy") {
              context.ui.toast.show({
                message: "session 正在执行，先 Esc 打断或等它完成",
                variant: "error",
              })
              return
            }

            // ── 3. 删除（server 级联删子线）。入参平铺：{ sessionID }，
            //    包 path 会被 client 以 ParseError at ["sessionID"] 拒绝 ──
            try {
              await context.client.session.remove({ sessionID: sid })
            } catch (err) {
              context.ui.toast.show({
                message: `删除失败：${String(err)}`,
                variant: "error",
              })
              return
            }
            context.data.session.invalidate(sid)

            // ── 4. 智能退出 ──
            if (context.ui.tabs.enabled()) {
              const tabs = context.ui.tabs.list()
              if (tabs.length > 1) {
                context.ui.tabs.close(sid)
                context.ui.toast.show({
                  message: "session 已删除，已关闭 tab",
                  variant: "success",
                })
                return
              }
            }
            // 单 tab / tabs 未启用：退出整个 TUI
            context.keymap.dispatch("app.exit")
          },
        },
      ],
    }))
  },
})
