using Backend.Data;
using Backend.Models;
using Microsoft.EntityFrameworkCore;

namespace Backend.Services;

public class MessagesService
{
    private readonly DiscordDbContext _dbContext;

    public MessagesService(DiscordDbContext dbContext)
    {
        _dbContext = dbContext;
    }
    
    public async Task<DiscordMessage> AddAsync(DiscordMessage message)
    {
        var existing = await _dbContext.Messages
            .FirstOrDefaultAsync(m => m.Id == message.Id);

        if (!(existing is null))
            return existing;
        await _dbContext.Messages.AddAsync(message);
        await _dbContext.SaveChangesAsync();
        
        return message;
    }

    public async Task<int> AddBulkAsync(
        IEnumerable<DiscordMessage> messages, CancellationToken cancellationToken)
    {
        var batch = messages.DistinctBy(message => message.Id).ToArray();
        if (batch.Length == 0)
            return 0;

        var ids = batch.Select(message => message.Id).ToArray();
        var existingIds = await _dbContext.Messages
            .Where(message => ids.Contains(message.Id))
            .Select(message => message.Id)
            .ToHashSetAsync(cancellationToken);
        var newMessages = batch.Where(message => !existingIds.Contains(message.Id)).ToArray();

        await _dbContext.Messages.AddRangeAsync(newMessages, cancellationToken);
        await _dbContext.SaveChangesAsync(cancellationToken);
        return newMessages.Length;
    }
    
    public async Task<bool> DeleteAsync(string id)
    {
        var message = await _dbContext.Messages.FindAsync(id);
        if (message != null)
        {
            _dbContext.Messages.Remove(message);
            await _dbContext.SaveChangesAsync();
            return true;
        }
        return false;
    }
    
    public async Task<bool> DeleteAllAsync()
    {
        _dbContext.Messages.RemoveRange(_dbContext.Messages);
        await _dbContext.SaveChangesAsync();
        return true;
    }

    // Probably not needed. Maybe if a message is edited?
    public async Task<bool> UpdateAsync(string id, DiscordMessage message)
    {
        var existingMessage = await _dbContext.Messages.FindAsync(id);
        if (existingMessage != null)
        {
            existingMessage.Content = message.Content;
            existingMessage.AuthorId = message.AuthorId;
            existingMessage.ChannelId = message.ChannelId;
            await _dbContext.SaveChangesAsync();
            return true;
        }
        return false;
    }

    public async Task<DiscordMessage?> GetByIdAsync(string id)
    {
        return await _dbContext.Messages.FindAsync(id);
    }
    
    public async Task<List<DiscordMessage>> GetByUserIdAsync(string userId)
    {
        return await _dbContext.Messages.Where(m => m.AuthorId == userId).ToListAsync();
    }
    
    public async Task<List<DiscordMessage>> GetAllAsync()
    {
        return await _dbContext.Messages.ToListAsync();
    }
    
    public async Task<DiscordMessage?> GetRecentByServerIdAsync(string serverId)
    {
        return await _dbContext.Messages.Where(m => m.Channel.ServerId == serverId).OrderByDescending(m => m.Timestamp).FirstOrDefaultAsync();
    }
}
