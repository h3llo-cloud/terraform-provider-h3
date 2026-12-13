# Общий профиль защиты для нескольких ALB: правила меняются в одном месте.
resource "h3_waf_profile" "public" {
  name        = "public-sites"
  description = "Сайты: WAF в режиме блокировки, блок по AS, лимит на вход"

  waf {
    mode = "blocking"
    managed_group {
      group  = "java"
      action = "off"
    }
  }

  list {
    name   = "bad-asn"
    type   = "asn"
    values = ["AS64500", "AS64501"]
  }

  # Страна и AS: IP Geolocation by DB-IP (https://db-ip.com), CC BY 4.0.
  custom_rule {
    name           = "bad-asn"
    action         = "block"
    condition_json = jsonencode({ field = "asn", list = "bad-asn" })
  }

  rate_limit {
    name           = "login"
    requests       = 10
    period_seconds = 60
    status         = 429
    ban_seconds    = 300
    condition_json = jsonencode({ field = "path", values = ["/login"] })
  }
}

resource "h3_alb" "site" {
  name           = "site"
  waf_profile_id = h3_waf_profile.public.id

  listener {
    protocol     = "http"
    port         = 80
    default_pool = "web"
  }

  pool {
    name = "web"
    member {
      ip   = "10.0.0.10"
      port = 8080
    }
  }
}
