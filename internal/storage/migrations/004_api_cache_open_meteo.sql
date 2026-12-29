ALTER TABLE external_api_cache DROP CONSTRAINT external_api_cache_provider_check;
ALTER TABLE external_api_cache ADD CONSTRAINT external_api_cache_provider_check
    CHECK (provider IN ('2gis', 'weatherapi', 'open-meteo'));
