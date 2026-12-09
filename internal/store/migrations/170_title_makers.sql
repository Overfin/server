-- A title's page keeps who made it, its studios, networks and countries, a
-- series' state and size, its release dates, IMDb ID and trailer now:
-- every film's and series' page kept is fetched again once (seasons keep
-- their time: see 049); a title only listed stays as it is (see 114).
UPDATE catalog_titles SET details_at = 0 WHERE details_at IS NOT NULL;
