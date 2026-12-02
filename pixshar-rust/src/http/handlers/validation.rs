use laravel::axum::body::{Body, to_bytes};
use laravel::prelude::*;
use serde_json::{Value, json};

pub(super) struct JsonFields {
    value: Value,
    issues: Vec<Value>,
}

impl JsonFields {
    pub async fn from_request(request: &Request, body: Body) -> Result<Self, Response> {
        let json_content = request.header("content-type").is_some_and(|header| {
            let mime = header.split(';').next().unwrap_or("").trim().to_ascii_lowercase();
            mime == "application/json" || mime.starts_with("application/") && mime.ends_with("+json")
        });
        let value = if json_content {
            let bytes = to_bytes(body, 64 * 1024)
                .await
                .map_err(|_| Response::new((StatusCode::PAYLOAD_TOO_LARGE, "Request body too large")))?;
            serde_json::from_slice(&bytes)
                .map_err(|_| Response::new((StatusCode::BAD_REQUEST, "Malformed JSON in request body")))?
        } else {
            json!({})
        };
        let mut fields = Self {
            value,
            issues: Vec::new(),
        };
        if !fields.value.is_object() {
            fields.issues.push(invalid_type("object", Some(&fields.value), &[]));
            return Err(fields.failure());
        }
        Ok(fields)
    }

    pub fn string(&mut self, field: &str, min: usize, max: usize, optional: bool) -> String {
        match self.value.get(field) {
            Some(Value::String(value)) => {
                let length = value.encode_utf16().count();
                if length < min {
                    self.issues.push(json!({
                        "code": "too_small", "minimum": min, "type": "string", "inclusive": true, "exact": false,
                        "message": format!("String must contain at least {min} character(s)"), "path": [field]
                    }));
                }
                if length > max {
                    self.issues.push(json!({
                        "code": "too_big", "maximum": max, "type": "string", "inclusive": true, "exact": false,
                        "message": format!("String must contain at most {max} character(s)"), "path": [field]
                    }));
                }
                value.clone()
            }
            None if optional => String::new(),
            value => {
                self.issues.push(invalid_type("string", value, &[field]));
                String::new()
            }
        }
    }

    pub fn slug(&mut self) -> String {
        let slug = self.string("slug", 1, 100, false);
        if self.value["slug"].is_string()
            && (slug.is_empty()
                || !slug
                    .bytes()
                    .all(|byte| matches!(byte, b'a'..=b'z' | b'0'..=b'9' | b'-')))
        {
            self.issues.push(json!({
                "code": "invalid_string", "validation": "regex", "message": "Invalid", "path": ["slug"]
            }));
        }
        slug
    }

    pub fn finish(self) -> Result<(), Response> {
        if self.issues.is_empty() {
            Ok(())
        } else {
            Err(self.failure())
        }
    }

    fn failure(self) -> Response {
        Response::new((
            StatusCode::BAD_REQUEST,
            Json(json!({
                "success": false, "error": { "issues": self.issues, "name": "ZodError" }
            })),
        ))
    }
}

fn invalid_type(expected: &str, value: Option<&Value>, path: &[&str]) -> Value {
    let received = json_type(value);
    let message = if value.is_none() {
        "Required".to_owned()
    } else {
        format!("Expected {expected}, received {received}")
    };
    json!({ "code": "invalid_type", "expected": expected, "received": received, "path": path, "message": message })
}

fn json_type(value: Option<&Value>) -> &'static str {
    match value {
        None => "undefined",
        Some(Value::Null) => "null",
        Some(Value::Array(_)) => "array",
        Some(Value::Object(_)) => "object",
        Some(Value::String(_)) => "string",
        Some(Value::Bool(_)) => "boolean",
        Some(Value::Number(_)) => "number",
    }
}

pub(super) fn auth_fields<const N: usize>(
    request: &Request,
    fields: [(&str, &str, bool); N],
) -> Result<Value, Response> {
    let value = request
        .content()
        .and_then(|body| serde_json::from_slice::<Value>(body).ok())
        .unwrap_or(Value::Null);
    let mut issues = Vec::new();
    if value.is_object() {
        for (field, expected, required) in fields {
            let field_value = value.get(field);
            let received = json_type(field_value);
            if received != expected && (field_value.is_some() || required) {
                issues.push(format!(
                    "[body.{field}] Invalid input: expected {expected}, received {received}"
                ));
            }
        }
    } else {
        let detail = value.is_null() && request.content().is_none();
        let kind = json_type((!detail).then_some(&value));
        issues.push(format!("[body] Invalid input: expected object, received {kind}"));
    }
    if issues.is_empty() {
        Ok(value)
    } else {
        Err(super::admin_auth::auth_error(
            StatusCode::BAD_REQUEST,
            "VALIDATION_ERROR",
            &issues.join("; "),
        ))
    }
}
