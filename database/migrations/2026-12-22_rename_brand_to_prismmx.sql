ALTER TABLE server_nodes
    MODIFY COLUMN agent_install_path VARCHAR(255) NOT NULL DEFAULT '/usr/local/bin/prismmx-agent',
    MODIFY COLUMN agent_config_path VARCHAR(255) NOT NULL DEFAULT '/etc/prismmx-agent.json',
    MODIFY COLUMN agent_service_name VARCHAR(128) NOT NULL DEFAULT 'prismmx-agent';

UPDATE server_nodes
SET agent_install_path = '/usr/local/bin/prismmx-agent'
WHERE agent_install_path = '/usr/local/bin/mxinhy-agent';

UPDATE server_nodes
SET agent_config_path = '/etc/prismmx-agent.json'
WHERE agent_config_path = '/etc/mxinhy-agent.json';

UPDATE server_nodes
SET agent_service_name = 'prismmx-agent'
WHERE agent_service_name = 'mxinhy-agent';

UPDATE system_settings
SET setting_value = 'PrismMX'
WHERE setting_key IN ('site_title', 'smtp_from_name')
  AND setting_value = 'Hysteria2 Panel';
