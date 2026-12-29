'use strict';

const byId = (id) => document.getElementById(id);
const tokenKey = 'igogo_token';
const timezone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
const form = byId('planner');
const options = byId('options');
const search = byId('search');
const account = byId('account');
const reminderForm = byId('reminder-form');
const segmentNames = {
  train: 'Электричка',
  suburban_train: 'Электричка',
  mcd: 'МЦД',
  mcc: 'МЦК',
  bus: 'Автобус',
  shuttle_bus: 'Маршрутка',
  trolleybus: 'Троллейбус',
  metro: 'Метро',
  tram: 'Трамвай',
  walk: 'Пешком',
  wait: 'Ожидание на остановке',
};
const errors = {
  400: 'Проверьте координаты и время выхода.',
  401: 'Войдите, чтобы продолжить.',
  404: 'Поездка не найдена или недоступна.',
  409: 'Время выхода уже прошло.',
  410: 'Вариант устарел. Найдите поездку заново.',
  422: 'Маршрут не найден. Попробуйте выбрать другой вид транспорта или время.',
  503: 'Сервис временно недоступен. Попробуйте позже.',
};
let savedTrip = null;

function node(tag, className, value) {
  const element = document.createElement(tag);
  if (className) element.className = className;
  if (value) element.textContent = value;
  return element;
}

function status(id, message, error = false) {
  const element = byId(id);
  element.textContent = message;
  element.hidden = !message;
  element.classList.toggle('error', error);
}

function localInputTime(date) {
  return new Date(date.getTime() - date.getTimezoneOffset() * 60000).toISOString().slice(0, 16);
}

function point(value) {
  const parts = value.split(',').map((part) => part.trim());
  if (parts.length !== 2 || parts.some((part) => !/^[+-]?(?:\d+(?:\.\d*)?|\.\d+)$/.test(part))) {
    throw new Error('Введите обе точки в формате «широта, долгота».');
  }
  const [lat, lon] = parts.map(Number);
  if (Math.abs(lat) > 90 || Math.abs(lon) > 180) {
    throw new Error('Широта должна быть от −90 до 90, долгота от −180 до 180.');
  }
  return { lat, lon };
}

async function api(path, method = 'GET', body) {
  const headers = { Accept: 'application/json' };
  const token = localStorage.getItem(tokenKey);
  if (token) headers.Authorization = 'Bearer ' + token;
  if (body) headers['Content-Type'] = 'application/json';
  let response;
  try {
    response = await fetch(path, { method, headers, body: body && JSON.stringify(body) });
  } catch {
    throw new Error('Не удалось связаться с сервером. Проверьте подключение.');
  }
  if (response.status === 401) {
    localStorage.removeItem(tokenKey);
    location.assign('/auth.html');
  }
  if (!response.ok) {
    const error = new Error(errors[response.status] || 'Не удалось выполнить запрос.');
    error.status = response.status;
    throw error;
  }
  return response.status === 204 ? null : response.json();
}

function time(value, zone, includeDate = false) {
  const fields = { timeZone: zone, hour: '2-digit', minute: '2-digit' };
  if (includeDate) Object.assign(fields, { day: 'numeric', month: 'short' });
  return new Intl.DateTimeFormat('ru-RU', fields).format(new Date(value));
}

function minutes(seconds) {
  const total = Math.ceil(seconds / 60);
  const hours = Math.floor(total / 60);
  const remainder = total % 60;
  return hours ? hours + ' ч' + (remainder ? ' ' + remainder + ' мин' : '') : total + ' мин';
}

function dateLabel(value, zone) {
  return new Intl.DateTimeFormat('ru-RU', {
    timeZone: zone, weekday: 'short', day: 'numeric', month: 'long', year: 'numeric',
  }).format(new Date(value));
}

function timeFact(list, label, value, date) {
  const entry = node('div');
  const detail = node('dd', '', value);
  if (date) detail.append(node('small', '', date));
  entry.append(node('dt', '', label), detail);
  list.append(entry);
}

function segmentName(segment) {
  return segmentNames[segment.transport_subtype] || segmentNames[segment.type] || 'Участок поездки';
}

function routeCard(option, zone) {
  const card = node('article', 'panel route');
  const rides = option.segments.filter((segment) => segment.type !== 'walk' && segment.type !== 'wait');
  const transport = [...new Set(rides.map(segmentName))].join(' + ');
  const startDate = dateLabel(option.leave_at, zone);
  const endDate = dateLabel(option.arrival_at, zone);
  const overnight = startDate !== endDate;
  const heading = node('header', 'route-heading');
  heading.append(node('p', 'route-date', overnight ? startDate + ' — ' + endDate : startDate));
  const title = node('h3', 'route-title');
  const departure = node('span', 'route-clock', time(option.leave_at, zone));
  departure.append(node('small', '', 'Выход'));
  const arrival = node('span', 'route-clock', time(option.arrival_at, zone));
  arrival.append(node('small', '', 'Прибытие'));
  const arrow = node('span', 'route-arrow', '→');
  arrow.setAttribute('aria-hidden', 'true');
  title.append(departure, arrow, arrival);
  heading.append(title);
  card.append(heading);
  card.append(node('p', 'route-note',
    transport + ' · ' + minutes(option.duration_sec) + ' в пути · ' +
    minutes(option.wait_sec) + ' ожидания' +
    (rides.length > 1 ? ' · Пересадок: ' + (rides.length - 1) : '')));
  if (option.segments.some((part) => !part.is_real)) {
    card.append(node('p', 'tag', 'Содержит тестовые данные'));
  }
  const list = node('ol', 'timeline');
  for (const segment of option.segments) {
    const item = node('li');
    const title = segmentName(segment);
    const name = segment.route_number ? title + ' · ' + segment.route_number : title;
    const from = segment.from.name || 'Точка отправления';
    const to = segment.to.name || 'Место назначения';
    item.append(node('strong', '', name));
    item.append(node('small', '', segment.type === 'wait' ? from : from + ' → ' + to));
    const facts = node('dl', 'segment-times');
    timeFact(facts, 'Начало', time(segment.departure_at, zone), overnight ? dateLabel(segment.departure_at, zone) : '');
    timeFact(facts, 'Конец', time(segment.arrival_at, zone), overnight ? dateLabel(segment.arrival_at, zone) : '');
    timeFact(facts, 'Длительность', minutes(segment.duration_sec));
    item.append(facts);
    list.append(item);
  }
  card.append(list);
  const forecast = option.weather;
  if (forecast?.is_real) {
    const temperature = new Intl.NumberFormat('ru-RU', { maximumFractionDigits: 1 }).format(forecast.temperature_c);
    card.append(node('p', 'route-note', 'Прогноз к прибытию: ' + temperature + ' °C · ' + forecast.description));
  } else {
    card.append(node('p', 'route-note', 'Прогноз на время прибытия недоступен.'));
  }
  if (option.warnings?.includes('partial_routes')) {
    card.append(node('p', 'route-note', 'Часть вариантов не удалось проверить.'));
  }
  return card;
}

function showSaved(trip) {
  savedTrip = trip;
  const card = routeCard(trip, trip.timezone);
  options.replaceChildren(card);
  byId('results-title').textContent = 'Сохранённая поездка';
  byId('saved').hidden = false;
  status('reminder-status', '');
  status('results-status', 'Поездка № ' + trip.id);
  history.replaceState(null, '', '/?trip=' + trip.id);
}

function showPlan(plan) {
  const cards = plan.options.map((option) => {
    const card = routeCard(option, plan.timezone);
    if (plan.plan_id) {
      const actions = node('div', 'actions');
      const save = node('button', 'secondary', 'Сохранить поездку');
      save.type = 'button';
      save.addEventListener('click', async () => {
        const buttons = options.querySelectorAll('button');
        buttons.forEach((button) => { button.disabled = true; });
        search.disabled = true;
        status('results-status', 'Сохраняем поездку…');
        try {
          showSaved(await api('/trips', 'POST', { plan_id: plan.plan_id, option_id: option.option_id }));
        } catch (error) {
          status('results-status', error.message, true);
        } finally {
          buttons.forEach((button) => { button.disabled = false; });
          search.disabled = false;
        }
      });
      actions.append(save);
      card.append(actions);
    }
    return card;
  });
  options.replaceChildren(...cards);
  status('results-status', plan.plan_id ? '' : 'Сохранение поездок недоступно в режиме просмотра.');
}

byId('departure').value = localInputTime(new Date(Date.now() + 15 * 60000));
byId('timezone').textContent = 'Часовой пояс: ' + timezone;
function fillExample() {
  byId('from').value = '55.766217597407035, 37.68511875355702';
  byId('to').value = '55.83435057287223, 37.62294567321137';
  byId('transport').value = '';
  byId('departure').value = localInputTime(new Date(Date.now() + 15 * 60000));
  status('form-status', '');
}

byId('example').addEventListener('click', fillExample);
byId('locate').addEventListener('click', () => {
  if (!navigator.geolocation) {
    status('form-status', 'Геолокация недоступна. Введите координаты вручную.', true);
    return;
  }
  status('form-status', 'Определяем местоположение…');
  navigator.geolocation.getCurrentPosition(({ coords }) => {
    byId('from').value = coords.latitude.toFixed(6) + ', ' + coords.longitude.toFixed(6);
    status('form-status', 'Начальная точка обновлена.');
  }, () => {
    status('form-status', 'Не удалось определить местоположение. Введите координаты вручную.', true);
  }, { timeout: 8000 });
});

form.addEventListener('submit', async (event) => {
  event.preventDefault();
  status('form-status', '');
  let payload;
  try {
    const departure = new Date(byId('departure').value);
    if (!(departure > new Date()) || departure.getTime() > Date.now() + 30 * 86400000) {
      throw new Error('Выберите будущее время в пределах 30 дней.');
    }
    const from = point(byId('from').value);
    const to = point(byId('to').value);
    if (from.lat === to.lat && from.lon === to.lon) throw new Error('Точки должны отличаться.');
    payload = { from, to, earliest_departure: departure.toISOString(), timezone, transport: byId('transport').value };
  } catch (error) {
    status('form-status', error.message, true);
    return;
  }
  search.disabled = true;
  savedTrip = null;
  byId('saved').hidden = true;
  byId('results-title').textContent = 'Варианты поездки';
  options.replaceChildren();
  history.replaceState(null, '', '/');
  status('results-status', 'Ищем подходящие рейсы…');
  try {
    showPlan(await api('/trips/plan', 'POST', payload));
  } catch (error) {
    status('results-status', error.message, true);
    if (error.status === 422) {
      const actions = node('div', 'actions');
      const example = node('button', 'secondary', 'Рассчитать пример');
      example.type = 'button';
      example.addEventListener('click', () => {
        fillExample();
        form.requestSubmit();
      });
      actions.append(example);
      options.replaceChildren(actions);
    }
  } finally {
    search.disabled = false;
  }
});

async function changeReminders(method) {
  if (!savedTrip) return;
  const trip = savedTrip;
  const buttons = reminderForm.querySelectorAll('button');
  buttons.forEach((button) => { button.disabled = true; });
  status('reminder-status', 'Обновляем напоминания…');
  try {
    const payload = method === 'PUT' ? { prepare_minutes: byId('prepare').valueAsNumber } : undefined;
    const result = await api('/trips/' + trip.id + '/reminders', method, payload);
    if (savedTrip !== trip) return;
    const message = result ? result.reminders.map((event) => {
      const label = event.kind === 'prepare' ? 'Подготовка' : 'Выход';
      return label + ' — ' + time(event.due_at, trip.timezone, true);
    }).join('; ') : 'Будущие напоминания отменены.';
    status('reminder-status', message);
  } catch (error) {
    if (savedTrip === trip) status('reminder-status', error.message, true);
  } finally {
    buttons.forEach((button) => { button.disabled = false; });
  }
}

reminderForm.addEventListener('submit', (event) => {
  event.preventDefault();
  changeReminders('PUT');
});
byId('cancel-reminders').addEventListener('click', () => changeReminders('DELETE'));

if (localStorage.getItem(tokenKey)) account.textContent = 'Аккаунт';
const savedID = new URLSearchParams(location.search).get('trip');
if (/^[1-9]\d*$/.test(savedID || '')) {
  search.disabled = true;
  status('results-status', 'Загружаем поездку…');
  api('/trips/' + savedID).then(showSaved).catch((error) => {
    status('results-status', error.message, true);
  }).finally(() => { search.disabled = false; });
}
