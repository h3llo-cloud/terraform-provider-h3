resource "h3_iam_custom_role" "deployer" {
  workspace_id = var.workspace_id
  name         = "deployer"
  title        = "Деплой в Kubernetes"
  description  = "Выкатка приложений и чтение артефактов"
  permissions  = ["k8s:read", "k8s:write", "k8s:kubeconfig", "s3:read"]
}
