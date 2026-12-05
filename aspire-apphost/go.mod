module apphost

go 1.26.0

require (
	apphost/modules/aspire v0.0.0
	operator v0.0.0
)

require go.yaml.in/yaml/v3 v3.0.6 // indirect

replace apphost/modules/aspire => ./.aspire/modules

replace operator => ..
