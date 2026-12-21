# Omit max_age and match the existing token's metadata before importing.
terraform import kestra_service_account_api_token.example {{service_account_id}}/{{token_id}}
