package dev.rugong.hermeschat

import android.app.Activity
import android.content.Context
import android.hardware.biometrics.BiometricManager
import android.hardware.biometrics.BiometricPrompt
import android.os.CancellationSignal
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import java.io.ByteArrayInputStream
import java.io.ByteArrayOutputStream
import java.net.Proxy
import java.net.URL
import java.nio.charset.StandardCharsets.UTF_8
import java.security.*
import java.security.cert.CertificateFactory
import java.security.cert.X509Certificate
import java.security.spec.ECGenParameterSpec
import java.security.spec.PKCS8EncodedKeySpec
import java.util.UUID
import javax.crypto.*
import javax.crypto.spec.GCMParameterSpec
import javax.net.ssl.*
import org.json.JSONObject
import org.json.JSONTokener
import kotlinx.coroutines.*
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

private fun b64(b:ByteArray)=Base64.encodeToString(b,Base64.NO_WRAP)
private fun raw(s:String)=Base64.decode(s,Base64.DEFAULT)
object BridgeSecrets {
    private const val APPROVE="dev.rugong.yt.approve.v1"
    private const val WRAP="dev.rugong.yt.wrap.v1"
    private fun keys()=KeyStore.getInstance("AndroidKeyStore").apply{ load(null) }
    private fun prefs(c:Context)=c.getSharedPreferences("yt-local",Context.MODE_PRIVATE)
    fun configured(c:Context)=prefs(c).contains("pair")
    fun forget(c:Context){
        prefs(c).edit().remove("pair").apply()
        keys().apply { if(!prefs(c).contains("gateway"))deleteEntry(WRAP);deleteEntry(APPROVE) }
    }
    fun store(c:Context,bytes:ByteArray){
        try{
            BridgeClient(JSONObject(String(bytes,UTF_8)))
            put(c,"pair",bytes)
        }finally{bytes.fill(0)}
    }
    fun storeGateway(c:Context,bytes:ByteArray){
        try{
            localConfig(String(bytes,UTF_8))
            put(c,"gateway",bytes)
        }finally{bytes.fill(0)}
    }
    private fun put(c:Context,name:String,bytes:ByteArray){
        require(bytes.size<=65536)
        val key=(keys().getKey(WRAP,null) as? SecretKey)?:KeyGenerator.getInstance("AES","AndroidKeyStore").run{
            init(KeyGenParameterSpec.Builder(WRAP,KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM).setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE).build())
            generateKey()
        }
        val cipher=Cipher.getInstance("AES/GCM/NoPadding").apply{init(Cipher.ENCRYPT_MODE,key)}
        cipher.updateAAD(name.toByteArray(UTF_8))
        check(prefs(c).edit().putString(name,b64(cipher.iv+cipher.doFinal(bytes))).commit())
    }
    private fun get(c:Context,name:String):String {
        val bytes=raw(checkNotNull(prefs(c).getString(name,null)))
        val cipher=Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.DECRYPT_MODE,keys().getKey(WRAP,null),GCMParameterSpec(128,bytes,0,12))
        cipher.updateAAD(name.toByteArray(UTF_8))
        val pair=cipher.doFinal(bytes,12,bytes.size-12)
        return try { String(pair,UTF_8) } finally { pair.fill(0) }
    }
    fun client(c:Context)=BridgeClient(JSONObject(get(c,"pair")))
    fun gateway(c:Context)=localConfig(get(c,"gateway"))
    fun publicKey(c:Context):String {
        val strong=BiometricManager.Authenticators.BIOMETRIC_STRONG
        require(c.getSystemService(BiometricManager::class.java).canAuthenticate(strong)==BiometricManager.BIOMETRIC_SUCCESS)
        if(!keys().containsAlias(APPROVE)){
            KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_EC,"AndroidKeyStore").apply{
                initialize(KeyGenParameterSpec.Builder(APPROVE,KeyProperties.PURPOSE_SIGN)
                    .setAlgorithmParameterSpec(ECGenParameterSpec("secp256r1"))
                    .setDigests(KeyProperties.DIGEST_SHA256).setUserAuthenticationRequired(true)
                    .setUserAuthenticationParameters(0,KeyProperties.AUTH_BIOMETRIC_STRONG)
                    .setInvalidatedByBiometricEnrollment(true).build())
            }.generateKeyPair()
        }
        return b64(keys().getCertificate(APPROVE).publicKey.encoded)
    }
    // The key is never exported to Termux. Approval applies to this exact reviewed version only.
    suspend fun sign(activity:Activity,t:JSONObject,payload:String):String=withContext(Dispatchers.Main){
        val signed=approvalPayload(t)
        require(payload==signed&&t.getString("status")=="approved"&&t.getLong("deadline")>System.currentTimeMillis()/1000)
        val signer=Signature.getInstance("SHA256withECDSA").apply { initSign(keys().getKey(APPROVE,null) as PrivateKey) }
        suspendCancellableCoroutine { cont ->
            val signal=CancellationSignal()
            cont.invokeOnCancellation{signal.cancel()}
            val prompt=BiometricPrompt.Builder(activity).setTitle("确认执行已评审的变更")
                .setSubtitle(t.getString("project")+" · "+t.getString("id").take(12)+" · v"+t.getInt("version"))
                .setAllowedAuthenticators(BiometricManager.Authenticators.BIOMETRIC_STRONG)
                .setNegativeButton("取消",activity.mainExecutor){_,_->cont.cancel()}.build()
            prompt.authenticate(BiometricPrompt.CryptoObject(signer),signal,activity.mainExecutor,object:BiometricPrompt.AuthenticationCallback(){
                override fun onAuthenticationSucceeded(r:BiometricPrompt.AuthenticationResult){
                    if(!cont.isActive)return
                    try{val sig=checkNotNull(r.cryptoObject?.signature);sig.update(payload.toByteArray(UTF_8));cont.resume(b64(sig.sign()))}
                    catch(e:Exception){cont.resumeWithException(e)}
                }
                override fun onAuthenticationError(code:Int,msg:CharSequence){if(cont.isActive)cont.resumeWithException(SecurityException())}
            })
        }
    }
}

class RemoteError(val detail:String, val code:String = ""):Exception()
private fun BridgeDiagnostic.asRemoteError() = RemoteError(message, code)

private inline fun <T> bridgeStage(phase: BridgePhase, block: () -> T): T = try {
    block()
} catch (e: RemoteError) {
    throw e
} catch (e: CancellationException) {
    throw e
} catch (e: Exception) {
    throw classifyBridgeException(e, phase).asRemoteError()
}

class BridgeClient(pair:JSONObject) {
    private val url=URL(pair.getString("url"))
    private val ssl:SSLSocketFactory
    init{
        validateEndpoint(url)
        ssl = bridgeStage(BridgePhase.CONNECT) { socketFactory(pair) }
    }
    private fun socketFactory(pair: JSONObject): SSLSocketFactory {
        val factory=CertificateFactory.getInstance("X.509")
        fun cert(name:String)=factory.generateCertificate(ByteArrayInputStream(pair.getString(name).toByteArray(UTF_8))) as X509Certificate
        val ca=cert("ca");val client=cert("clientCert")
        ca.checkValidity();client.checkValidity();client.verify(ca.publicKey)
        val der=raw(pair.getString("clientKey").lineSequence().filterNot{it.startsWith("---")}.joinToString(""))
        val key=KeyFactory.getInstance("EC").generatePrivate(PKCS8EncodedKeySpec(der));der.fill(0)
        val pw=CharArray(0)
        val store=KeyStore.getInstance("PKCS12").apply{load(null);setKeyEntry("client",key,pw,arrayOf(client,ca))}
        val roots=KeyStore.getInstance(KeyStore.getDefaultType()).apply{load(null);setCertificateEntry("issuer",ca)}
        val keys=KeyManagerFactory.getInstance(KeyManagerFactory.getDefaultAlgorithm()).apply{init(store,pw)}
        val trust=TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm()).apply{init(roots)}
        return SSLContext.getInstance("TLSv1.3").apply{init(keys.keyManagers,trust.trustManagers,null)}.socketFactory
    }
    private fun send(device:Boolean,obj:JSONObject):JSONObject = bridgeStage(BridgePhase.CONNECT) {
        val target=if(device) URL(url,"/device") else url
        val conn=target.openConnection(Proxy.NO_PROXY) as HttpsURLConnection
        try{
            conn.sslSocketFactory=ssl;conn.requestMethod="POST";conn.doOutput=true;conn.useCaches=false
            conn.connectTimeout=8000;conn.readTimeout=45000;conn.instanceFollowRedirects=false
            conn.setRequestProperty("Content-Type","application/json");conn.setRequestProperty("Accept","application/json, text/event-stream")
            val body=obj.toString().toByteArray(UTF_8)
            conn.setFixedLengthStreamingMode(body.size)
            conn.connect()
            conn.outputStream.use{it.write(body)}
            readResponse(conn)
        }finally{conn.disconnect()}
    }
    private fun readResponse(conn: HttpsURLConnection): JSONObject = bridgeStage(BridgePhase.READ) {
        val status = conn.responseCode
        if (status != 200) throw classifyHttpError(status).asRemoteError()
        val buffer = ByteArrayOutputStream()
        conn.inputStream.use { stream ->
            val b = ByteArray(8192)
            while (true) {
                val n = stream.read(b)
                if (n < 0) break
                require(buffer.size() + n <= 2 * 1024 * 1024)
                buffer.write(b, 0, n)
            }
        }
        val r = JSONObject(String(buffer.toByteArray(), UTF_8))
        if (r.has("error")) {
            val text = r.optJSONObject("error")?.optString("message") ?: (r.opt("error") as? String).orEmpty()
            throw classifyServerMessage(text).asRemoteError()
        }
        r.getJSONObject("result")
    }
    fun device(op:String,args:JSONObject)=send(true,JSONObject().put("op",op).put("args",args))
    fun call(name:String,args:JSONObject=JSONObject()):Any{
        val params=JSONObject().put("name",name).put("arguments",args)
        val o=send(false,JSONObject().put("jsonrpc","2.0").put("id",UUID.randomUUID().toString()).put("method","tools/call").put("params",params))
        return bridgeStage(BridgePhase.READ) {
            val text = o.getJSONArray("content").getJSONObject(0).getString("text")
            if (o.optBoolean("isError")) throw classifyServerMessage(text).asRemoteError()
            JSONTokener(text).nextValue()
        }
    }
}
