# Ключ CI: только загрузка в два бакета, публичные ACL бакетов игнорируются.
resource "h3_s3_access_key" "ci" {
  name   = "ci-uploads"
  access = "write_only"
  scope = {
    type    = "buckets"
    buckets = ["artifacts", "builds"]
  }
  ignore_public_acls = true
}

# Чтение логов приложения: один бакет, только ключи под префиксом app/, срок до 1 марта 2027.
resource "h3_s3_access_key" "logs" {
  name   = "logs-reader"
  access = "read_only"
  scope = {
    type    = "prefix"
    buckets = ["logs"]
    prefix  = "app/"
  }
  expires_at = "2027-03-01T00:00:00Z"
}

# Секрет известен только после создания и хранится в состоянии: защищайте состояние.
output "ci_secret_access_key" {
  value     = h3_s3_access_key.ci.secret_access_key
  sensitive = true
}
