# Application load balancer with a WAF profile (PREVIEW), access rules and a rate limit.
resource "h3_alb" "example" {
  name = "web"
  size = "S"

  listener {
    protocol          = "http"
    port              = 80
    redirect_to_https = true
  }

  listener {
    protocol        = "https"
    port            = 443
    certificate_ids = [var.certificate_id]
    default_pool    = "app"

    rule {
      path_prefix = "/api"
      pool        = "api"
    }
  }

  pool {
    name = "app"
    member {
      ip   = h3_vm.web.internal_ip
      port = 8080
    }
    health_check {
      type = "http"
      path = "/healthz"
    }
  }

  pool {
    name      = "api"
    algorithm = "least_connections"
    member {
      ip   = h3_vm.api.internal_ip
      port = 9000
    }
  }

  # Start in detection mode, look at the matched rules, then switch to "blocking".
  waf {
    mode     = "detection"
    paranoia = 1

    # W1: закрепить версию управляемых правил (см. data "h3_waf_catalog") и только журналировать SQLi.
    ruleset_version = "4.25"
    managed_group {
      group  = "sqli"
      action = "count"
    }

    # A false positive of the rich-text editor on one path.
    exclusion {
      rule_ids    = [941160]
      path_prefix = "/api/articles"
    }
  }

  # The office skips rate limits and the WAF.
  access_rule {
    name         = "office"
    action       = "allow"
    source_cidrs = ["203.0.113.0/24"]
  }

  access_rule {
    name        = "no-git"
    action      = "deny"
    path_prefix = "/.git"
  }

  # At most 5 login attempts per 10 s from one address.
  rate_limit {
    name           = "login"
    requests       = 5
    period_seconds = 10
    by             = "ip_path"
    path_prefix    = "/login"
  }

  # W1 (PREVIEW): именованные списки и свои правила с условием на JSON.
  list {
    name   = "partners"
    type   = "ip"
    values = ["198.51.100.0/24", "192.0.2.10"]
  }

  # Админка: только из России и Беларуси, кроме адресов партнёров.
  # Страна и AS: IP Geolocation by DB-IP (https://db-ip.com), CC BY 4.0.
  custom_rule {
    name   = "admin-geo"
    action = "block"
    condition_json = jsonencode({
      and = [
        { field = "path", op = "prefix", values = ["/admin"] },
        { not = { field = "country", values = ["RU", "BY"] } },
        { not = { field = "ip", list = "partners" } },
      ]
    })
    response {
      status       = 403
      content_type = "application/json"
      body         = jsonencode({ error = "forbidden" })
    }
  }

  # Ботов не блокировать, а считать и помечать меткой bot.
  custom_rule {
    name   = "bots"
    action = "count"
    labels = ["bot"]
    condition_json = jsonencode({
      field = "header", name = "User-Agent", op = "contains", values = ["bot", "crawler"], ignoreCase = true
    })
  }

  # API: 600 запросов в минуту на ключ API, после превышения бан на 10 минут.
  rate_limit {
    name           = "api-key"
    requests       = 600
    period_seconds = 60
    ban_seconds    = 600
    condition_json = jsonencode({ field = "path", op = "prefix", values = ["/api/"] })
    key {
      type = "header"
      name = "X-Api-Key"
    }
  }
}

variable "certificate_id" {
  type = string
}
