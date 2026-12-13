# Публичный ключ подписи (PEM) — для проверки подписей вне платформы.
data "h3_kms_public_key" "release" {
  name = h3_kms_key.release.name
}

output "release_public_key" {
  value = data.h3_kms_public_key.release.public_key
}
