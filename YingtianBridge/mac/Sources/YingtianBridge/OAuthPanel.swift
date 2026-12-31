import Network
import SwiftUI

// Only bound on explicit "SCM 授权" and only to 127.0.0.1. The bridge core
// verifies issuer, redirect URI, PKCE, state and TLS before any code exchange.
@MainActor final class Loopback: ObservableObject {
    private var listener: NWListener?
    private var expiry: Task<Void, Never>?
    private var clients = [ObjectIdentifier: NWConnection]()
    private var waiting: CheckedContinuation<String, Error>?
    @Published var callback = ""
    func close() {
        listener?.cancel()
        listener = nil
        expiry?.cancel()
        for c in clients.values { c.cancel() }
        clients.removeAll()
        waiting?.resume(throwing: Problem("无法开始授权回调。"))
        waiting = nil
    }
    func begin() async throws -> String {
        close()
        callback = ""
        let params = NWParameters.tcp
        params.requiredLocalEndpoint = .hostPort(host: "127.0.0.1", port: .any)
        let l = try NWListener(using: params)
        self.listener = l
        return try await withCheckedThrowingContinuation { token in
            self.waiting = token
            l.stateUpdateHandler = { [weak self, weak l] state in
                Task { @MainActor in
                    guard let self, let l, self.listener === l else { return }
                    switch state {
                    case .ready:
                        guard let port = l.port else {
                            self.close()
                            return
                        }
                        self.waiting?.resume(returning: "http://127.0.0.1:\(port.rawValue)/callback")
                        self.waiting = nil
                    case .failed: self.close()
                    default: break
                    }
                }
            }
            l.newConnectionHandler = { [weak self, weak l] client in
                Task { @MainActor in
                    guard let self, let l, self.listener === l, self.clients.count < 4, let port = l.port else {
                        client.cancel()
                        return
                    }
                    let key = ObjectIdentifier(client)
                    self.clients[key] = client
                    client.start(queue: .main)
                    client.receive(minimumIncompleteLength: 1, maximumLength: 16384) {
                        [weak self, weak l] data, _, _, _ in
                        Task { @MainActor in
                            guard let self, let l, self.listener === l else {
                                client.cancel()
                                return
                            }
                            self.clients[key] = nil
                            let url = Self.requestURL(data, port: port.rawValue)
                            if let url { self.callback = url }
                            let reply =
                                "HTTP/1.1 200 OK\r\nContent-Type: text/plain; charset=utf-8\r\nCache-Control: no-store\r\nConnection: close\r\n\r\n请返回玄戒连接器核对并完成授权。"
                            client.send(
                                content: Data(reply.utf8), completion: .contentProcessed { _ in client.cancel() })
                        }
                    }
                }
            }
            l.start(queue: .main)
            expiry = Task { [weak self] in
                do { try await Task.sleep(nanoseconds: 600_000_000_000) } catch { return }
                self?.close()
            }
        }
    }
    nonisolated static func requestURL(_ packet: Data?, port: UInt16) -> String? {
        guard let packet, let line = String(data: packet, encoding: .utf8)?.components(separatedBy: "\r\n").first
        else { return nil }
        let f = line.split(separator: " ")
        guard f.count == 3, f[0] == "GET", f[1].hasPrefix("/callback?"), f[1].contains("code="),
            f[1].contains("state=")
        else { return nil }
        return "http://127.0.0.1:\(port)" + f[1]
    }
}

struct RefreshState: Codable {
    let token, client, redirect: String
}
struct OAuthPanel: View {
    @EnvironmentObject var m: Dashboard
    @Binding var service: Service
    @StateObject private var loop = Loopback()
    @State private var address = ""
    @State private var client = ""
    @State private var redirect = ""
    @State private var status = ""
    var account: String { Secrets.oauthAccount(service, "", "", "read") }
    var locked: Bool { m.busy || m.dirty || m.runtime.running }
    var body: some View {
        Text("先应用服务配置，再单独登录。只申请读取范围，不借用其他客户端的登录状态。").foregroundStyle(.secondary).font(.callout)
        HStack {
            Button("新建授权…") { begin() }.disabled(locked)
            Button("独立刷新") { refresh() }.disabled(locked)
            Button("清除本机授权", role: .destructive) { clear() }.disabled(locked)
        }
        if !address.isEmpty {
            Text(verbatim: address).lineLimit(4).textSelection(.enabled).font(.caption.monospaced())
            Button("在浏览器打开授权页", systemImage: "safari") {
                if let url = URL(string: address), url.scheme == "https" { NSWorkspace.shared.open(url) }
            }.disabled(locked)
            SecureField("回调 URL", text: $loop.callback, prompt: Text("回调自动填入，或手动粘贴"))
            Button("核对回调并兑换凭据") { complete() }.disabled(loop.callback.isEmpty || locked)
        }
        if !status.isEmpty { Text(status).font(.callout).foregroundStyle(.secondary) }
    }
    func begin() {
        m.perform {
            try await Secrets.authenticate("申请连接器专用的 SCM 只读授权")
            let redirect = try await loop.begin()
            do {
                guard
                    let result = try await m.channel.call(
                        "oauth_begin",
                        ["service": service.id, "clientId": "", "redirectUri": redirect, "scope": "read"]) as? Fields
                else { throw Problem("授权响应不完整") }
                address = result.string("url")
                client = result.string("clientId")
                self.redirect = redirect
                status = "请核对浏览器中的服务与权限。"
            } catch {
                loop.close()
                throw error
            }
        }
    }
    func complete() {
        let callback = loop.callback.trimmed
        guard callback.hasPrefix(redirect + "?"), !client.isEmpty else {
            m.error = "回调与当前授权不匹配"
            return
        }
        m.perform {
            let config = service
            let id = client
            let target = redirect
            loop.close()
            loop.callback = ""
            address = ""
            let result = try await m.channel.call("oauth_complete", ["service": config.id, "callbackUrl": callback])
            try receive(result, client: id, redirect: target, original: config)
        }
    }
    func refresh() {
        let key = account
        let config = service
        m.perform {
            try await Secrets.authenticate("使用连接器专用凭据刷新授权")
            guard let data = try Secrets.read(key) else { throw Problem("尚无本机独立授权，请先新建。") }
            let saved = try JSONDecoder().decode(RefreshState.self, from: data)
            // A crashed rotation cannot replay the previous refresh token.
            try Secrets.remove(key)
            let response = try await m.channel.call(
                "oauth_refresh",
                [
                    "service": config.id, "clientId": saved.client, "redirectUri": saved.redirect, "scope": "read",
                    "refreshToken": saved.token,
                ])
            try receive(response, client: saved.client, redirect: saved.redirect, original: config)
        }
    }
    func receive(_ value: Any, client: String, redirect: String, original: Service) throws {
        guard let result = value as? Fields, !result.string("accessToken").isEmpty,
            !result.string("refreshToken").isEmpty, original == service
        else { throw Problem("授权状态不明确，请重新申请独立授权。") }
        let data = try JSONEncoder().encode(
            RefreshState(token: result.string("refreshToken"), client: client, redirect: redirect))
        try Secrets.store(account, data)
        service.token = result.string("accessToken")
        status = "已取得本次授权，请点“认证并应用”。重启后如需此服务，请执行独立刷新。"
    }
    func clear() {
        m.perform {
            try await Secrets.authenticate("清除本机独立授权")
            try Secrets.remove(account)
            service.token = ""
            loop.close()
            address = ""
            status = "仅移除本机凭据。请应用设置，并按需在 SCM 服务端撤销授权。"
        }
    }
}
