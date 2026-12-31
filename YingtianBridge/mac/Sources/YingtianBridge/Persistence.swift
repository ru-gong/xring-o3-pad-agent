import CryptoKit
import Foundation
import LocalAuthentication
import Security

enum Secrets {
    static func item(_ account: String) -> [String: Any] {
        [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: "dev.rugong.YingtianBridge",
            kSecAttrAccount as String: account,
        ]
    }
    static func read(_ account: String) throws -> Data? {
        var query = item(account)
        query[kSecReturnData as String] = true
        query[kSecMatchLimit as String] = kSecMatchLimitOne
        var result: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &result)
        if status == errSecItemNotFound { return nil }
        guard status == errSecSuccess, let bytes = result as? Data else {
            throw Problem("钥匙串不可读（\(status)）。原有配置保持不变。")
        }
        return bytes
    }
    static func store(_ account: String, _ bytes: Data) throws {
        var query = item(account)
        query[kSecValueData as String] = bytes
        // Default login keychain. Do not request iCloud or entitlement-based access groups.
        var status = SecItemAdd(query as CFDictionary, nil)
        if status == errSecDuplicateItem {
            status = SecItemUpdate(item(account) as CFDictionary, [kSecValueData as String: bytes] as CFDictionary)
        }
        guard status == errSecSuccess else { throw Problem("钥匙串保存失败（\(status)）") }
    }
    static func remove(_ account: String) throws {
        let status = SecItemDelete(item(account) as CFDictionary)
        guard status == errSecSuccess || status == errSecItemNotFound else { throw Problem("清理独立授权失败（\(status)）") }
    }
    static func random32() throws -> Data {
        var bytes = [UInt8](repeating: 0, count: 32)
        guard SecRandomCopyBytes(kSecRandomDefault, bytes.count, &bytes) == errSecSuccess else {
            throw Problem("系统随机数不可用")
        }
        return Data(bytes)
    }
    static func oauthAccount(_ s: Service, _ client: String, _ redirect: String, _ scope: String) -> String {
        let fields = [s.id, s.url, s.caPem, client, redirect, scope]
        let digest = SHA256.hash(data: (try? JSONEncoder().encode(fields)) ?? Data())
        return "oauth-v1-" + Data(digest).base64EncodedString()
    }
    static func authenticate(_ action: String, approval: Bool = false) async throws {
        let context = LAContext()
        defer { context.invalidate() }
        var policy: LAPolicy = .deviceOwnerAuthentication
        if approval {
            var failure: NSError?
            if context.canEvaluatePolicy(.deviceOwnerAuthenticationWithBiometrics, error: &failure) {
                context.localizedFallbackTitle = ""
                policy = .deviceOwnerAuthenticationWithBiometrics
            } else if let failure,
                failure.code != LAError.biometryNotAvailable.rawValue
                    && failure.code != LAError.biometryNotEnrolled.rawValue
            {
                throw Problem("本机生物认证暂不可用，未执行。")
            }
        }
        guard try await context.evaluatePolicy(policy, localizedReason: action)
        else { throw Problem("本机认证未通过。") }
    }
}

enum Persistence {
    static let folder = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0]
        .appendingPathComponent("YingtianBridge", isDirectory: true)
    static let config = folder.appendingPathComponent("policy.enc")
    static func load() throws -> (Settings, SymmetricKey) {
        let files = FileManager.default
        try files.createDirectory(
            at: folder, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
        let info = try files.attributesOfItem(atPath: folder.path)
        guard info[.type] as? FileAttributeType == .typeDirectory, info[.ownerAccountID] as? Int == Int(getuid())
        else {
            throw Problem("应用数据目录身份异常，停止加载")
        }
        try files.setAttributes([.posixPermissions: 0o700], ofItemAtPath: folder.path)
        let stored = try Secrets.read("settings-v1")
        if files.fileExists(atPath: config.path) {
            guard let raw = stored, raw.count == 32 else { throw Problem("配置密钥不可用，无法恢复授权。") }
            let key = SymmetricKey(data: raw)
            return (try unseal(Data(contentsOf: config), key: key), key)
        }
        guard !files.fileExists(atPath: folder.appendingPathComponent("state.enc").path) else {
            throw Problem("检测到孤立的提案文件，请先恢复原配置。")
        }
        let raw = try stored ?? Secrets.random32()
        if stored == nil { try Secrets.store("settings-v1", raw) }
        var initial = Settings()
        initial.stateKey = try Secrets.random32().base64EncodedString()
        let key = SymmetricKey(data: raw)
        try save(initial, key: key)
        return (initial, key)
    }
    static func seal(_ settings: Settings, key: SymmetricKey) throws -> Data {
        guard let box = try AES.GCM.seal(JSONEncoder().encode(settings.persistent), using: key).combined else {
            throw Problem("无法加密配置")
        }
        return box
    }
    static func unseal(_ bytes: Data, key: SymmetricKey) throws -> Settings {
        let plain = try AES.GCM.open(AES.GCM.SealedBox(combined: bytes), using: key)
        return try JSONDecoder().decode(Settings.self, from: plain)
    }
    static func save(_ settings: Settings, key: SymmetricKey) throws {
        try seal(settings, key: key).write(to: config, options: .atomic)
        try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: config.path)
    }

    // Create a fresh directory with exclusive creation. Never overwrite an existing client key.
    static func exportPad(_ id: Identity, network: Network, at url: URL) throws {
        guard !id.ca.isEmpty && !id.clientCert.isEmpty && !id.clientKey.isEmpty else { throw Problem("配对结果不完整") }
        let payload = try JSONEncoder().encode([
            "url": network.endpointURL, "ca": id.ca, "clientCert": id.clientCert, "clientKey": id.clientKey,
        ])
        guard mkdir(url.path, 0o700) == 0 else { throw Problem("无法新建凭据目录，现有文件未改动。") }
        let files = [
            "ca.pem": id.ca, "client.pem": id.clientCert, "client.key": id.clientKey,
            "pad.json": String(decoding: payload, as: UTF8.self),
        ]
        do {
            for (name, value) in files {
                let dest = url.appendingPathComponent(name)
                let fd = open(dest.path, O_WRONLY | O_CREAT | O_EXCL | O_NOFOLLOW, 0o600)
                guard fd >= 0 else { throw Problem("无法单独写入凭据") }
                let file = FileHandle(fileDescriptor: fd, closeOnDealloc: true)
                try file.write(contentsOf: Data(value.utf8))
                try file.close()
            }
        } catch {
            for name in files.keys { try? FileManager.default.removeItem(at: url.appendingPathComponent(name)) }
            rmdir(url.path)
            throw error
        }
    }
}
