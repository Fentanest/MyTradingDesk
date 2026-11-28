pub(crate) fn is_short_code(code: &str) -> bool {
    let bytes = code.as_bytes();
    bytes.len() == 6
        && bytes[0].is_ascii_digit()
        && bytes
            .iter()
            .all(|b| b.is_ascii_digit() || b.is_ascii_uppercase())
}

pub(crate) fn normalize(raw: &str) -> Option<String> {
    let code = raw.trim().to_ascii_uppercase();
    let is_short_numeric = |candidate: &str| {
        (1..=6).contains(&candidate.len()) && candidate.bytes().all(|b| b.is_ascii_digit())
    };
    let symbol = code
        .strip_prefix('A')
        .filter(|suffix| is_short_code(suffix) || is_short_numeric(suffix))
        .unwrap_or(&code);
    if is_short_code(symbol) {
        Some(symbol.to_owned())
    } else if is_short_numeric(symbol) {
        Some(format!("{symbol:0>6}"))
    } else {
        None
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn domestic_short_code_contract() {
        let rows: Vec<[String; 2]> = serde_json::from_str(include_str!(
            "../../contracts/domestic-stock-code-cases.json"
        ))
        .unwrap();
        assert!(!rows.is_empty());
        for [input, expected] in rows {
            assert_eq!(normalize(&input).unwrap_or_default(), expected, "{input:?}");
        }
    }
}
