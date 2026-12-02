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
    let received = match value {
        None => "undefined",
        Some(Value::Null) => "null",
        Some(Value::Array(_)) => "array",
        Some(Value::Object(_)) => "object",
        Some(Value::String(_)) => "string",
        Some(Value::Bool(_)) => "boolean",
        Some(Value::Number(_)) => "number",
    };
    let message = if value.is_none() {
        "Required".to_owned()
    } else {
        format!("Expected {expected}, received {received}")
    };
    json!({ "code": "invalid_type", "expected": expected, "received": received, "path": path, "message": message })
}
