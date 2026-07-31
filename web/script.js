let profiles = [];
let currentProfileId = null;
let statusInterval = null;
let logInterval = null;

document.addEventListener('DOMContentLoaded', () => {
    loadProfiles();
    loadStatus();
    loadLogs();

    // Кнопки
    document.getElementById('add-profile').addEventListener('click', addProfile);
    document.getElementById('start-btn').addEventListener('click', startV2Ray);
    document.getElementById('stop-btn').addEventListener('click', stopV2Ray);
    document.getElementById('save-config').addEventListener('click', saveConfig);
    document.getElementById('import-sub').addEventListener('click', importSubscription);

    // Вкладки
    document.querySelectorAll('.tab').forEach(tab => {
        tab.addEventListener('click', () => {
            document.querySelectorAll('.tab').forEach(t => t.classList.remove('active'));
            tab.classList.add('active');
            document.querySelectorAll('.tab-content').forEach(tc => tc.style.display = 'none');
            document.getElementById(tab.dataset.tab).style.display = 'flex';
        });
    });

    // Периодическое обновление статуса и логов
    statusInterval = setInterval(loadStatus, 2000);
    logInterval = setInterval(loadLogs, 3000);
});

async function loadProfiles() {
    const res = await fetch('/api/profiles');
    profiles = await res.json();
    renderProfileList();
}

function renderProfileList() {
    const list = document.getElementById('profile-list');
    list.innerHTML = '';
    profiles.forEach(p => {
        const li = document.createElement('li');
        li.className = p.is_active ? 'active' : '';
        li.innerHTML = `<span>${p.name}</span>
                        <button class="delete-btn" data-id="${p.id}">✕</button>`;
        li.addEventListener('click', (e) => {
            if (e.target.classList.contains('delete-btn')) return;
            selectProfile(p.id);
        });
        const del = li.querySelector('.delete-btn');
        del.addEventListener('click', (e) => {
            e.stopPropagation();
            deleteProfile(p.id);
        });
        list.appendChild(li);
    });
}

async function selectProfile(id) {
    currentProfileId = id;
    const res = await fetch(`/api/profile/${id}`);
    const profile = await res.json();
    document.getElementById('profile-name').textContent = profile.name;
    document.getElementById('profile-id').textContent = profile.id;
    document.getElementById('config-editor').value = JSON.stringify(profile.config, null, 2);
    // Подсветка активного в списке
    document.querySelectorAll('.profile-list li').forEach(li => li.classList.remove('active'));
    const items = document.querySelectorAll('.profile-list li');
    for (let li of items) {
        if (li.querySelector('.delete-btn').dataset.id === id) {
            li.classList.add('active');
            break;
        }
    }
}

async function addProfile() {
    const name = prompt('Введите имя профиля:');
    if (name === null) return;
    const config = prompt('Введите JSON конфигурации:');
    if (!config) return;
    try {
        JSON.parse(config); // валидация
    } catch {
        alert('Невалидный JSON');
        return;
    }
    const res = await fetch('/api/profiles', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ name, config: JSON.parse(config) })
    });
    if (res.ok) {
        loadProfiles();
    } else {
        alert('Ошибка добавления профиля');
    }
}

async function deleteProfile(id) {
    if (!confirm('Удалить профиль?')) return;
    const res = await fetch(`/api/profile/${id}`, { method: 'DELETE' });
    if (res.ok) {
        if (currentProfileId === id) {
            currentProfileId = null;
            document.getElementById('profile-name').textContent = '';
            document.getElementById('profile-id').textContent = '';
            document.getElementById('config-editor').value = '';
        }
        loadProfiles();
    }
}

async function saveConfig() {
    if (!currentProfileId) {
        alert('Выберите профиль');
        return;
    }
    const configText = document.getElementById('config-editor').value;
    let config;
    try {
        config = JSON.parse(configText);
    } catch {
        alert('Невалидный JSON');
        return;
    }
    const res = await fetch(`/api/profile/${currentProfileId}`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ config })
    });
    if (res.ok) {
        alert('Сохранено');
        loadProfiles();
    } else {
        alert('Ошибка сохранения');
    }
}

async function startV2Ray() {
    if (!currentProfileId) {
        alert('Выберите профиль');
        return;
    }
    const res = await fetch('/api/start', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ profile_id: currentProfileId })
    });
    if (res.ok) {
        loadStatus();
        loadProfiles();
    } else {
        alert('Ошибка запуска');
    }
}

async function stopV2Ray() {
    await fetch('/api/stop', { method: 'POST' });
    loadStatus();
    loadProfiles();
}

async function loadStatus() {
    const res = await fetch('/api/status');
    const data = await res.json();
    const label = document.getElementById('status-label');
    label.textContent = data.status === 'running' ? '▶ Работает' :
                        data.status === 'error' ? '⚠ Ошибка' : '⏹ Остановлен';
    label.className = 'status ' + data.status;
    if (data.active_id && data.active_id !== currentProfileId) {
        // обновить активный в списке
        loadProfiles();
    }
}

async function loadLogs() {
    const res = await fetch('/api/logs');
    const logs = await res.json();
    const viewer = document.getElementById('log-viewer');
    viewer.textContent = logs.join('\n');
    viewer.scrollTop = viewer.scrollHeight;
}

async function importSubscription() {
    const url = prompt('Введите URL подписки:');
    if (!url) return;
    const res = await fetch('/api/subscription', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ url })
    });
    if (res.ok) {
        loadProfiles();
    } else {
        alert('Ошибка импорта подписки (функция в разработке)');
    }
}
