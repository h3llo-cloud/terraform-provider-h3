terraform {
  required_providers {
    h3 = {
      source  = "h3llo-cloud/h3"
      version = "~> 0.3"
    }
  }
}

# export H3_KEY_ID=... H3_SECRET_KEY=... H3_PROJECT_ID=...
# Ключу API нужны scopes kms:write (создание и изменение) и kms:delete (для terraform destroy).
# KMS в режиме PREVIEW, платный: ключ 2,80 ₽ в месяц, операции — по Тарифам (подраздел 2.11).
provider "h3" {}

# Симметричный ключ: шифрование, расшифрование, ключи данных для конвертного шифрования.
# Автоматическая ротация раз в 30 дней; старые версии расшифровывают свои шифротексты.
resource "h3_kms_key" "orders" {
  name            = "orders"
  rotation_period = "720h"
}

# Асимметричный ключ подписи. Удалить его можно, только сняв защиту:
# deletion_protection = false, apply, затем destroy.
resource "h3_kms_key" "release" {
  name      = "release-signing"
  algorithm = "ecdsa-p256"
}

data "h3_kms_public_key" "release" {
  name = h3_kms_key.release.name
}

output "release_public_key" {
  value = data.h3_kms_public_key.release.public_key
}

output "orders_primary_version" {
  value = h3_kms_key.orders.primary_version
}
