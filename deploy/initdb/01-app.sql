-- Выполняется один раз, при создании пустого тома базы.
-- Приложение работает под своей ролью без прав суперпользователя,
-- суперпользователь postgres нужен только для обслуживания.
\getenv app_password APP_DB_PASSWORD
CREATE ROLE liquidrive LOGIN PASSWORD :'app_password';
CREATE DATABASE liquidrive OWNER liquidrive;

-- статистика по запросам; создать расширение может только суперпользователь
\connect liquidrive
CREATE EXTENSION pg_stat_statements;
