//! M3.4：provider 模型凭据加解密（与 Go `internal/nodes/crypto.go` 对偶）。
//!
//! - 会话密钥：`HKDF-SHA256(ikm=rawNodeToken, salt=nodeId, info="autobot-v2-node-session-v1")`
//!   → 32 字节 AES-256-GCM key（网关下发 `provider.config` 用，M3-D3）；
//! - 本地解锁密钥：`HKDF-SHA256(ikm=rawNodeToken, salt=b"", info="autobot-v2-provider-v1")`
//!   → 32 字节 key（本地 `providers` 表再加密一层，token 不落库）；
//! - 密文格式：`nv1:<base64(12B nonce)>:<base64(ciphertext||16B tag)>`；
//! - AAD：`node:<nodeId>:provider:<providerId>:<field>`（field=apiKey|authToken）。
//!
//! 所有错误信息都不包含 token、明文凭据或密文。

use aes_gcm::aead::{Aead, KeyInit, Payload};
use aes_gcm::{Aes256Gcm, Nonce};
use base64::engine::general_purpose::STANDARD as B64;
use base64::Engine;
use hkdf::Hkdf;
use sha2::Sha256;

pub const SEALED_PREFIX: &str = "nv1:";
pub const NODE_SESSION_INFO: &str = "autobot-v2-node-session-v1";
pub const LOCAL_PROVIDER_INFO: &str = "autobot-v2-provider-v1";
pub const NONCE_LEN: usize = 12;
pub const KEY_LEN: usize = 32;

/// provider 字段 AAD：绑定节点、服务商与字段名（防跨节点/跨字段重放）。
pub fn provider_aad(node_id: &str, provider_id: &str, field: &str) -> String {
    format!("node:{node_id}:provider:{provider_id}:{field}")
}

/// 本地 provider 表再加密使用的 AAD（不含节点名；本地库本身按节点隔离）。
pub fn local_provider_aad(provider_id: &str, field: &str) -> String {
    format!("local:provider:{provider_id}:{field}")
}

fn hkdf_key(ikm: &str, salt: &[u8], info: &str) -> Result<[u8; KEY_LEN], String> {
    if ikm.trim().is_empty() {
        return Err("node token is empty".into());
    }
    let hk = Hkdf::<Sha256>::new(Some(salt), ikm.as_bytes());
    let mut okm = [0u8; KEY_LEN];
    hk.expand(info.as_bytes(), &mut okm)
        .map_err(|_| "derive provider key failed".to_string())?;
    Ok(okm)
}

/// 传输会话密钥派生（与 Go `deriveNodeSessionKey` 一致）。
pub fn derive_node_session_key(token: &str, node_id: &str) -> Result<[u8; KEY_LEN], String> {
    if node_id.trim().is_empty() {
        return Err("nodeId is empty".into());
    }
    hkdf_key(token, node_id.as_bytes(), NODE_SESSION_INFO)
}

/// 本地 provider 解锁密钥派生（M3-D3）。
pub fn derive_local_key(token: &str) -> Result<[u8; KEY_LEN], String> {
    hkdf_key(token, b"", LOCAL_PROVIDER_INFO)
}

fn random_nonce() -> Result<[u8; NONCE_LEN], String> {
    let mut nonce = [0u8; NONCE_LEN];
    getrandom::getrandom(&mut nonce).map_err(|_| "generate nonce failed".to_string())?;
    Ok(nonce)
}

fn seal_with_key_nonce(
    key: &[u8; KEY_LEN],
    aad: &str,
    plaintext: &str,
    nonce: &[u8; NONCE_LEN],
) -> Result<String, String> {
    if plaintext.is_empty() {
        return Ok(String::new());
    }
    let cipher = Aes256Gcm::new_from_slice(key).map_err(|_| "init cipher failed".to_string())?;
    let ct = cipher
        .encrypt(
            Nonce::from_slice(nonce),
            Payload {
                msg: plaintext.as_bytes(),
                aad: aad.as_bytes(),
            },
        )
        .map_err(|_| "encrypt failed".to_string())?;
    Ok(format!(
        "{SEALED_PREFIX}{}:{}",
        B64.encode(nonce),
        B64.encode(ct)
    ))
}

/// 用指定 nonce 加密（跨语言 fixture/测试向量用；运行时用随机 nonce）。
pub fn seal_with_key_and_nonce(
    key: &[u8; KEY_LEN],
    aad: &str,
    plaintext: &str,
    nonce: &[u8; NONCE_LEN],
) -> Result<String, String> {
    seal_with_key_nonce(key, aad, plaintext, nonce)
}

/// 用随机 nonce 加密；空明文返回空串（不生成密文）。
pub fn seal_with_key(key: &[u8; KEY_LEN], aad: &str, plaintext: &str) -> Result<String, String> {
    if plaintext.is_empty() {
        return Ok(String::new());
    }
    let nonce = random_nonce()?;
    seal_with_key_nonce(key, aad, plaintext, &nonce)
}

/// 解密 `nv1:` 密文；错误信息不含密文/明文。
pub fn open_with_key(key: &[u8; KEY_LEN], aad: &str, sealed: &str) -> Result<String, String> {
    let rest = sealed
        .strip_prefix(SEALED_PREFIX)
        .ok_or_else(|| "unsupported sealed format".to_string())?;
    let mut parts = rest.split(':');
    let (Some(nonce_b64), Some(ct_b64), None) = (parts.next(), parts.next(), parts.next()) else {
        return Err("malformed sealed payload".into());
    };
    let nonce = B64
        .decode(nonce_b64)
        .map_err(|_| "malformed sealed nonce".to_string())?;
    if nonce.len() != NONCE_LEN {
        return Err("malformed sealed nonce".into());
    }
    let ct = B64
        .decode(ct_b64)
        .map_err(|_| "malformed sealed ciphertext".to_string())?;
    if ct.is_empty() {
        return Err("malformed sealed ciphertext".into());
    }
    let cipher = Aes256Gcm::new_from_slice(key).map_err(|_| "init cipher failed".to_string())?;
    let plain = cipher
        .decrypt(
            Nonce::from_slice(&nonce),
            Payload {
                msg: &ct,
                aad: aad.as_bytes(),
            },
        )
        .map_err(|_| "sealed payload authentication failed".to_string())?;
    String::from_utf8(plain).map_err(|_| "sealed payload is not utf8".to_string())
}

/// 用节点 token 派生的会话密钥解密 provider 字段密文。
pub fn open_from_node(
    token: &str,
    node_id: &str,
    provider_id: &str,
    field: &str,
    sealed: &str,
) -> Result<String, String> {
    let key = derive_node_session_key(token, node_id)?;
    open_with_key(&key, &provider_aad(node_id, provider_id, field), sealed)
}

/// 用节点 token 派生的会话密钥加密 provider 字段（测试/自检用）。
pub fn seal_for_node(
    token: &str,
    node_id: &str,
    provider_id: &str,
    field: &str,
    plaintext: &str,
) -> Result<String, String> {
    let key = derive_node_session_key(token, node_id)?;
    seal_with_key(&key, &provider_aad(node_id, provider_id, field), plaintext)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn aad_binds_node_provider_and_field() {
        assert_eq!(
            provider_aad("rt-aa", "prov-1", "apiKey"),
            "node:rt-aa:provider:prov-1:apiKey"
        );
    }

    #[test]
    fn round_trip_and_wrong_binding_rejected() {
        let sealed = seal_for_node("tok", "rt-1", "p1", "apiKey", "secret").unwrap();
        assert!(sealed.starts_with(SEALED_PREFIX));
        assert_eq!(
            open_from_node("tok", "rt-1", "p1", "apiKey", &sealed).unwrap(),
            "secret"
        );
        assert!(open_from_node("tok2", "rt-1", "p1", "apiKey", &sealed).is_err());
        assert!(open_from_node("tok", "rt-2", "p1", "apiKey", &sealed).is_err());
        assert!(open_from_node("tok", "rt-1", "p2", "apiKey", &sealed).is_err());
        assert!(open_from_node("tok", "rt-1", "p1", "authToken", &sealed).is_err());
    }

    #[test]
    fn empty_plaintext_seals_to_empty() {
        let key = derive_local_key("tok").unwrap();
        assert_eq!(seal_with_key(&key, "aad", "").unwrap(), "");
    }
}
