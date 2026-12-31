//! Versioned cache envelope. The payload is the boundary's bincode, not another serialization of its JSON.

const MAGIC: &[u8; 8] = b"PCACHE01";
pub const HEADER_LEN: usize = MAGIC.len() + 1 + 4;

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
#[repr(u8)]
pub enum Kind {
    Launch = 1,
    Chat = 2,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Fault {
    Truncated,
    Magic,
    Kind,
    Checksum,
}

/// CRC-32/ISO-HDLC, reflected. Compute the lookup table at compile time; no platform library is needed.
fn crc32(bytes: &[u8]) -> u32 {
    const TABLE: [u32; 256] = {
        let mut table = [0; 256];
        let mut i = 0;
        while i < table.len() {
            let mut value = i as u32;
            let mut bit = 0;
            while bit < 8 {
                value = (value >> 1) ^ if value & 1 != 0 { 0xedb8_8320 } else { 0 };
                bit += 1;
            }
            table[i] = value;
            i += 1;
        }
        table
    };
    !bytes
        .iter()
        .fold(u32::MAX, |crc, byte| TABLE[usize::from(crc as u8 ^ byte)] ^ (crc >> 8))
}

/// Write this header followed by `payload`. Keeping them separate avoids a second copy of a multi-MiB tail.
pub fn encode_header(kind: Kind, payload: &[u8]) -> [u8; HEADER_LEN] {
    let mut header = [0; HEADER_LEN];
    header[..8].copy_from_slice(MAGIC);
    header[8] = kind as u8;
    header[9..].copy_from_slice(&crc32(payload).to_le_bytes());
    header
}

pub fn decode(kind: Kind, bytes: &[u8]) -> Result<&[u8], Fault> {
    let (header, payload) = bytes.split_at_checked(HEADER_LEN).ok_or(Fault::Truncated)?;
    if &header[..8] != MAGIC {
        return Err(Fault::Magic);
    }
    if header[8] != kind as u8 {
        return Err(Fault::Kind);
    }
    if header[9..] != crc32(payload).to_le_bytes() {
        return Err(Fault::Checksum);
    }
    Ok(payload)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn known_crc_and_header_layout() {
        assert_eq!(
            &encode_header(Kind::Chat, b"123456789"),
            b"PCACHE01\x02\x26\x39\xf4\xcb"
        );
        assert_eq!(&encode_header(Kind::Launch, &[]), b"PCACHE01\x01\0\0\0\0");
    }

    #[test]
    fn every_truncation_and_single_bit_change_is_detected() {
        for len in 0..=40 {
            let payload: Vec<u8> = (0..len).map(|i| (i as u8).wrapping_mul(97)).collect();
            let mut bytes = [encode_header(Kind::Launch, &payload).as_slice(), &payload].concat();
            assert_eq!(decode(Kind::Launch, &bytes), Ok(payload.as_slice()));
            assert_eq!(decode(Kind::Chat, &bytes), Err(Fault::Kind));
            for end in 0..bytes.len() {
                assert!(decode(Kind::Launch, &bytes[..end]).is_err());
                for bit in 0..8 {
                    bytes[end] ^= 1 << bit;
                    assert!(decode(Kind::Launch, &bytes).is_err());
                    bytes[end] ^= 1 << bit;
                }
            }
        }
    }
}
