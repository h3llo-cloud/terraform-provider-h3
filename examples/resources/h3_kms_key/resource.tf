# Симметричный ключ для шифрования данных приложения, ротация раз в 30 дней.
resource "h3_kms_key" "orders" {
  name            = "orders"
  rotation_period = "720h"
}

# Ключ подписи ECDSA P-256. Защиту от удаления оставляем включённой (по умолчанию).
resource "h3_kms_key" "release" {
  name      = "release-signing"
  algorithm = "ecdsa-p256"
}
