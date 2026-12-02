use aes_gcm::Aes256Gcm;
use aes_gcm::aead::{AeadInOut, KeyInit, Nonce};
use subtle::ConstantTimeEq;
use unicode_normalization::UnicodeNormalization;

pub fn verify_password(password: &str, stored: &str) -> bool {
    let Some((salt, encoded)) = stored.split_once(':') else {
        return false;
    };
    let mut expected = [0; 64];
    if salt.len() != 32 || hex::decode_to_slice(encoded, &mut expected).is_err() {
        return false;
    }

    derive_key(password, salt).is_ok_and(|actual| bool::from(actual.ct_eq(&expected)))
}

pub fn hash_password(password: &str) -> laravel::Result<String> {
    let salt = hex::encode(random_bytes::<16>()?);
    Ok(format!("{salt}:{}", hex::encode(derive_key(password, &salt)?)))
}

pub fn encrypt_password(password: &str, key: &str) -> laravel::Result<String> {
    let mut decoded_key = [0; 32];
    hex::decode_to_slice(key, &mut decoded_key)
        .map_err(|_| laravel::Error::msg("Invalid Pixshar gallery encryption key"))?;
    let cipher = Aes256Gcm::new_from_slice(&decoded_key).expect("AES-256 uses 32-byte keys");
    let iv = random_bytes::<12>()?;
    let nonce = Nonce::<Aes256Gcm>::try_from(iv.as_slice()).expect("AES-GCM uses a 12-byte nonce");
    let mut encrypted = password.as_bytes().to_vec();
    let tag = cipher
        .encrypt_inout_detached(&nonce, b"", encrypted.as_mut_slice().into())
        .map_err(|_| laravel::Error::msg("Could not encrypt gallery password"))?;

    // Existing Pixshar readers and backfills expect this exact envelope.
    Ok(format!(
        "enc1:{}:{}:{}",
        hex::encode(iv),
        hex::encode(encrypted),
        hex::encode(tag)
    ))
}

pub fn random_bytes<const N: usize>() -> laravel::Result<[u8; N]> {
    let mut bytes = [0; N];
    getrandom::fill(&mut bytes).map_err(|_| laravel::Error::msg("Operating system randomness unavailable"))?;
    Ok(bytes)
}

fn derive_key(password: &str, salt: &str) -> laravel::Result<[u8; 64]> {
    // Node's scrypt uses the ASCII hex salt as bytes, with NFKC on the password.
    let normalized = password.nfkc().collect::<String>();
    let params = scrypt::Params::new(14, 16, 1, 64).expect("valid legacy scrypt parameters");
    let mut key = [0; 64];
    scrypt::scrypt(normalized.as_bytes(), salt.as_bytes(), &params, &mut key)
        .map_err(|_| laravel::Error::msg("Could not derive the gallery password hash"))?;
    Ok(key)
}
