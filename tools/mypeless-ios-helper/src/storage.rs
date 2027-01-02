use base64::prelude::*;
use isideload::{anisette::remote_v3::ANISETTE_STATE_KEY, util::storage::SideloadingStorage};
use sha2::{Digest, Sha256};
use std::{
    collections::HashMap,
    sync::{Arc, Mutex},
};
use zeroize::Zeroizing;

#[derive(Clone, Default)]
pub struct InMemoryStorage(Arc<Mutex<HashMap<String, Zeroizing<String>>>>);

impl InMemoryStorage {
    pub fn import_state(&self, value: &str) -> crate::error::Result<()> {
        if value.is_empty() {
            return Ok(());
        }
        let bytes = Zeroizing::new(
            BASE64_STANDARD
                .decode(value)
                .map_err(|_| crate::error::Code::Invalid)?,
        );
        plist::from_bytes::<plist::Dictionary>(&bytes).map_err(|_| crate::error::Code::Invalid)?;
        self.store(ANISETTE_STATE_KEY, value)
            .map_err(|_| crate::error::Code::Internal.into())
    }

    pub fn state(&self) -> Option<String> {
        self.export(ANISETTE_STATE_KEY)
    }

    pub fn key(email: &str) -> String {
        format!("{}/key", hex::encode(Sha256::digest(email.as_bytes())))
    }

    pub fn export(&self, key: &str) -> Option<String> {
        self.0
            .lock()
            .unwrap_or_else(|err| err.into_inner())
            .get(key)
            .map(|value| value.to_string())
    }
}

impl SideloadingStorage for InMemoryStorage {
    fn store(&self, key: &str, value: &str) -> std::result::Result<(), rootcause::Report> {
        self.0
            .lock()
            .unwrap_or_else(|err| err.into_inner())
            .insert(key.to_owned(), Zeroizing::new(value.to_owned()));
        Ok(())
    }

    fn retrieve(&self, key: &str) -> std::result::Result<Option<String>, rootcause::Report> {
        Ok(self.export(key))
    }

    fn delete(&self, key: &str) -> std::result::Result<bool, rootcause::Report> {
        Ok(self
            .0
            .lock()
            .unwrap_or_else(|err| err.into_inner())
            .remove(key)
            .is_some())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn state_and_private_key_round_trip() {
        let storage = InMemoryStorage::default();
        let mut plist = Vec::new();
        plist::to_writer_xml(&mut plist, &plist::Dictionary::new()).unwrap();
        let encoded = BASE64_STANDARD.encode(plist);
        storage.import_state(&encoded).unwrap();
        assert_eq!(storage.clone().state(), Some(encoded));
        assert!(storage.import_state("invalid").is_err());
        let name = InMemoryStorage::key("test@example.com");
        assert_eq!(name.len(), 68);
        assert!(name.ends_with("/key"));
        storage.store_data(&name, b"test-fixture").unwrap();
        assert_eq!(
            storage.clone().export(&name),
            Some(BASE64_STANDARD.encode(b"test-fixture"))
        );
        assert!(storage.delete(&name).unwrap());
        assert!(storage.retrieve_data(&name).unwrap().is_none());
    }
}
