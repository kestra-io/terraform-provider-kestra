# Omit max_age and match the existing token's metadata before importing.
terraform import kestra_user_api_token.example {{user_id}}/{{token_id}}
