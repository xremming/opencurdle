# Sends alerts for the deployment envs.
# This is an example module: it only declares its interface.

variable "alert_template" {
  type        = string
  description = "Alert text; this module fills in $${env} and $${summary}."
}

variable "watched_envs" {
  type        = list(string)
  description = "The envs to monitor."
}
